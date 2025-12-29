import pytest
from httpx import AsyncClient

from app.main import app


@pytest.mark.asyncio
async def test_health():
    async with AsyncClient(app=app, base_url="http://test") as ac:
        r = await ac.get("/health")
        assert r.status_code == 200
        assert r.json().get("status") == "ok"


@pytest.mark.asyncio
async def test_status():
    async with AsyncClient(app=app, base_url="http://test") as ac:
        r = await ac.get("/status")
        assert r.status_code == 200
        data = r.json()
        assert "active_deployment_pipelines" in data
