import os
import json
from datetime import datetime
from typing import Optional

from docker_client import DockerClient


class Deployment:
    def __init__(self, deployment_id: str, application_dir: str, environment: str, image_tag: str, secrets_dir: Optional[str], data_dir: Optional[str]):
        self.id = deployment_id
        self.application_dir = application_dir
        self.environment = environment
        self.image_tag = image_tag
        self.secrets_dir = secrets_dir
        self.data_dir = data_dir
        self.status = "queued"
        self.logs = ""
        self.started_at = None
        self.finished_at = None
        self.details = {}

    def load_secrets(self):
        env = {}
        if not self.secrets_dir:
            return env
        # Load any top-level secrets files as ENV=content
        try:
            for entry in os.listdir(self.secrets_dir):
                path = os.path.join(self.secrets_dir, entry)
                if os.path.isfile(path):
                    with open(path, "r") as fh:
                        val = fh.read().strip()
                        env[entry] = val
                # also support per-application directory: secrets/<app>/<file>
            app_secrets_dir = os.path.join(self.secrets_dir, os.path.basename(self.application_dir))
            if os.path.isdir(app_secrets_dir):
                for entry in os.listdir(app_secrets_dir):
                    path = os.path.join(app_secrets_dir, entry)
                    if os.path.isfile(path):
                        with open(path, "r") as fh:
                            val = fh.read().strip()
                            env[entry] = val
        except FileNotFoundError:
            pass
        return env

    def load_deploy_json(self):
        deploy_json_path = os.path.join(self.application_dir, "deploy.json")
        env = {}
        try:
            with open(deploy_json_path, "r") as fh:
                doc = json.load(fh)
                env = doc.get("environments", {}).get(self.environment, {})
        except FileNotFoundError:
            # Not required; allow compose-only deployments
            pass
        return env

    # DockerClient handles running docker commands.

    async def run(self):
        self.status = "running"
        self.started_at = datetime.utcnow()
        try:
            # Load secrets and deploy json
            env = os.environ.copy()
            secrets = self.load_secrets()
            env.update(secrets)
            deploy_vars = self.load_deploy_json()
            env.update(deploy_vars)
            # Expose image tag as TAG env var
            if self.image_tag:
                env["TAG"] = self.image_tag
                env["IMAGE_TAG"] = self.image_tag

            compose_file = os.path.join(self.application_dir, "docker-compose.yml")
            if not os.path.isfile(compose_file):
                self.status = "failed"
                self.logs += f"compose file not found at {compose_file}\n"
                self.finished_at = datetime.utcnow()
                return

            # Step 1: pull images
            docker = DockerClient()
            rc, out, err = await docker.pull(compose_file, env=env, cwd=self.application_dir)
            self.logs += f"--- PULL ---\n{out}\n{err}\n"
            if rc != 0:
                self.status = "failed"
                self.logs += f"Pull exited with code {rc}\n"
                self.finished_at = datetime.utcnow()
                return

            # Step 2: up -d
            rc, out, err = await docker.up(compose_file, env=env, cwd=self.application_dir, detach=True)
            self.logs += f"--- UP ---\n{out}\n{err}\n"
            if rc != 0:
                self.status = "failed"
                self.logs += f"Up exited with code {rc}\n"
                self.finished_at = datetime.utcnow()
                return

            # Success
            self.status = "success"
            self.finished_at = datetime.utcnow()
        except Exception as ex:
            self.status = "failed"
            self.logs += f"Exception: {ex}\n"
            self.finished_at = datetime.utcnow()

    def to_dict(self):
        return {
            "id": self.id,
            "status": self.status,
            "started_at": self.started_at.isoformat() if self.started_at else None,
            "finished_at": self.finished_at.isoformat() if self.finished_at else None,
            "logs": self.logs,
            "details": self.details,
        }
