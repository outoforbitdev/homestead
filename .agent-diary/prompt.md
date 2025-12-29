Create a Python FastAPI application for deploying Docker containers. The application should itself be containerized so that it can be run in a Docker container, but with the local machine's Docker service exposed. This application should be loosely based on the python script defined in oodwebserversetup/deploy/deploy.py. When the application is started, it should take the following parameters:

* applications - a directory where definitions for deployable applications can be found. These definitions are in the form of a docker compose file and a json file.
* secrets - a directory where secret values are stored.
* data - a directory where data for applications can be stored (e.g. volumes for postgres containers)

It should have the following endpoints:

* /health - just returns whether the application is healthy
* /status - returns details about the service: number of active containers, active deployment pipelines
* /deploy/start - starts a deployment. This requires an application, an environment, and an image tag. If a deployment is started successfully, this endpoint should return a deployment id used to check the status of the deployment
* /deploy/status - returns the status of a deployment. This requires a deployment id.

How deploys should happen:
1. Create an instance of the `Deployment` class
2. Load secrets and environment variables into the environment
3. Use docker compose to pull updated images and create new containers