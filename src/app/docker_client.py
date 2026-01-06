import asyncio
import shlex
import subprocess
from typing import Optional


class DockerClient:
    """Simple wrapper for Docker Compose commands used by Deployment.

    This class encapsulates the subprocess execution so it can be mocked or
    replaced in tests.
    """

    async def _run_command(self, cmd: str, env: Optional[dict] = None, cwd: Optional[str] = None):
        # Use subprocess.run in a thread to keep implementation simple
        loop = asyncio.get_running_loop()

        def run():
            completed = subprocess.run(
                cmd, shell=True, capture_output=True, env=env, cwd=cwd, text=True
            )
            return completed

        completed = await loop.run_in_executor(None, run)
        return completed.returncode, completed.stdout, completed.stderr

    async def pull(self, compose_file: str, env: Optional[dict] = None, cwd: Optional[str] = None):
        cmd = f"docker compose -f {shlex.quote(compose_file)} pull"
        return await self._run_command(cmd, env=env, cwd=cwd)

    async def up(self, compose_file: str, env: Optional[dict] = None, cwd: Optional[str] = None, detach: bool = True):
        cmd = f"docker compose -f {shlex.quote(compose_file)} up"
        if detach:
            cmd += " -d"
        return await self._run_command(cmd, env=env, cwd=cwd)
