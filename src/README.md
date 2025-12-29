# Deploy Service

A small FastAPI service that manages Docker Compose-based deployments by interacting with the host Docker daemon.

Features
- /health
- /status
- /deploy/start (start a deployment)
- /deploy/status (check deployment status)

Running

The service expects three paths to be supplied at process start (environment variables or CLI flags):
- APPLICATIONS_DIR - directory containing application directories (each containing `docker-compose.yml` and `deploy.json`)
- SECRETS_DIR - directory containing files with secret values (filename => value)
- DATA_DIR - directory for application data

Example (local development):

APPLICATIONS_DIR=./apps SECRETS_DIR=./secrets DATA_DIR=./data uvicorn app.main:app --reload

Docker (recommended):
Mount the host Docker socket so the service can talk to the host daemon:

docker run -it --rm \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v $APPLICATIONS_DIR:/apps \
  -v $SECRETS_DIR:/secrets \
  -v $DATA_DIR:/data \
  -e APPLICATIONS_DIR=/apps \
  -e SECRETS_DIR=/secrets \
  -e DATA_DIR=/data \
  deploy-service:latest

Notes
- Deployments assume `docker compose` is available inside the container and `docker-compose.yml` uses environment variables for image tags when applicable (e.g., `image: repo/service:${TAG}`).
- This is a minimal prototype for demonstration and should be hardened for production use.
