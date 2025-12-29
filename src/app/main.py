import argparse
import os
import asyncio
import uuid
from typing import Dict
from contextlib import asynccontextmanager

from fastapi import FastAPI, HTTPException
from fastapi.responses import JSONResponse

import docker
from models import StartDeploymentRequest, StartDeploymentResponse, DeploymentStatus
from deployment import Deployment


@asynccontextmanager
async def lifespan(app):
    # ensure directories exist
    for key, path in CONFIG.items():
        if path and not os.path.isdir(path):
            os.makedirs(path, exist_ok=True)
    yield

app = FastAPI(title="Deploy Service", lifespan=lifespan)

# global deployments store (in-memory). For production use, persist to DB
DEPLOYMENTS: Dict[str, Deployment] = {}

# Config will be set at process start (CLI or env)
CONFIG = {
    "applications": os.environ.get("APPLICATIONS_DIR", "./applications"),
    "secrets": os.environ.get("SECRETS_DIR", "./secrets"),
    "data": os.environ.get("DATA_DIR", "./data"),
}


@app.get("/health")
async def health():
    return JSONResponse({"status": "ok"})


@app.get("/status")
async def status():
    # number of active containers from docker
    try:
        client = docker.from_env()
        containers = client.containers.list()
        active_containers = len(containers)
    except Exception:
        active_containers = None

    active_deployments = sum(1 for d in DEPLOYMENTS.values() if d.status in ("queued", "running"))

    return {
        "active_containers": active_containers,
        "active_deployment_pipelines": active_deployments,
        "deployments": [{"id": d.id, "status": d.status} for d in DEPLOYMENTS.values()],
    }


@app.post("/deploy/start", response_model=StartDeploymentResponse)
async def deploy_start(req: StartDeploymentRequest):
    app_dir = os.path.join(CONFIG["applications"], req.application)
    if not os.path.isdir(app_dir):
        raise HTTPException(status_code=404, detail=f"application directory not found: {app_dir}")

    deployment_id = str(uuid.uuid4())
    deployment = Deployment(deployment_id, application_dir=app_dir, environment=req.environment, image_tag=req.image_tag, secrets_dir=CONFIG.get("secrets"), data_dir=CONFIG.get("data"))
    DEPLOYMENTS[deployment_id] = deployment

    # schedule deployment to run in background
    asyncio.create_task(_run_deployment_async(deployment))

    return StartDeploymentResponse(deployment_id=deployment_id)


async def _run_deployment_async(deployment: Deployment):
    await deployment.run()


@app.get("/deploy/status", response_model=DeploymentStatus)
async def deploy_status(deployment_id: str):
    d = DEPLOYMENTS.get(deployment_id)
    if not d:
        raise HTTPException(status_code=404, detail="deployment not found")
    data = d.to_dict()
    return JSONResponse(data)


def parse_args():
    parser = argparse.ArgumentParser(description="Deploy Service")
    parser.add_argument("--applications", help="Path to applications dir", default=os.environ.get("APPLICATIONS_DIR"))
    parser.add_argument("--secrets", help="Path to secrets dir", default=os.environ.get("SECRETS_DIR"))
    parser.add_argument("--data", help="Path to data dir", default=os.environ.get("DATA_DIR"))
    return parser.parse_args()


if __name__ == "__main__":
    args = parse_args()
    if args.applications:
        CONFIG["applications"] = args.applications
    if args.secrets:
        CONFIG["secrets"] = args.secrets
    if args.data:
        CONFIG["data"] = args.data

    import uvicorn
    # When run directly, pass the app object so imports resolve correctly
    uvicorn.run(app, host="0.0.0.0", port=8080, reload=False)
