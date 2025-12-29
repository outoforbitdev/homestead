from pydantic import BaseModel
from typing import Optional, Dict
from datetime import datetime


class StartDeploymentRequest(BaseModel):
    application: str
    environment: str
    image_tag: str


class StartDeploymentResponse(BaseModel):
    deployment_id: str


class DeploymentStatus(BaseModel):
    id: str
    status: str
    started_at: Optional[datetime]
    finished_at: Optional[datetime]
    logs: Optional[str]
    details: Optional[Dict]
