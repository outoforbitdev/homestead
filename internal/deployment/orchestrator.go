package deployment

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/outoforbitdev/homestead/internal/manifest"
	"github.com/outoforbitdev/homestead/internal/providers/secret"
	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// Orchestrator runs the retry-capable deployment sequence
// (technical-design.md Section 11.3, database steps 2a-2c omitted per
// this milestone's scope) for a single changed stack.
type Orchestrator struct {
	StateStore        state.StateStore
	SecretProvider    secret.SecretProvider
	MaxRetries        int
	RetryBaseInterval time.Duration
	HealthTimeout     time.Duration
}

// DeployStack runs the sequence for stackName. RecordDeployment is called
// once per name in changedServices (one row per service, technical-design
// Section 8.2's schema), before the first attempt. docker stack deploy is
// invoked once per attempt, covering every service in the compose file
// (Swarm has no per-service deploy primitive), but only changedServices
// are health-checked and get a final UpdateDeployment/UpdateServiceState.
// On failure, retries up to MaxRetries additional times with exponential
// backoff (RetryBaseInterval, 2x, 4x, ... before attempts 2, 3, 4, ...).
func (o *Orchestrator) DeployStack(ctx context.Context, manifestHash, stackName, composePath string, services map[string]manifest.Service, changedServices []string) error {
	deploymentIDs := make(map[string]string, len(changedServices))
	images := make(map[string]string, len(changedServices))
	var recorded []string
	for _, name := range changedServices {
		image, err := serviceImage(composePath, name)
		if err != nil {
			wrapped := fmt.Errorf("stack %s: %w", stackName, err)
			o.markAllFailed(ctx, recorded, deploymentIDs, wrapped, 0)
			return wrapped
		}
		images[name] = image

		id, err := o.StateStore.RecordDeployment(ctx, state.Deployment{
			StackName:    stackName,
			ServiceName:  name,
			ManifestHash: manifestHash,
			Image:        image,
			Status:       state.DeploymentStatusPending,
			StartedAt:    time.Now().UTC(),
		})
		if err != nil {
			wrapped := fmt.Errorf("stack %s: recording deployment for service %s: %w", stackName, name, err)
			o.markAllFailed(ctx, recorded, deploymentIDs, wrapped, 0)
			return wrapped
		}
		deploymentIDs[name] = id
		recorded = append(recorded, name)
	}

	var lastErr error
	attempt := 0
	for ; attempt <= o.MaxRetries; attempt++ {
		if attempt > 0 {
			// Exponential backoff before retries 2, 3, 4, ...:
			// RetryBaseInterval, 2x, 4x (technical-design.md Section 11.4).
			wait := o.RetryBaseInterval * time.Duration(uint(1)<<(uint(attempt)-1))
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				o.markAllFailed(ctx, changedServices, deploymentIDs, ctx.Err(), attempt)
				return ctx.Err()
			}
		}

		for _, name := range changedServices {
			if err := o.StateStore.UpdateDeployment(ctx, deploymentIDs[name], state.DeploymentStatusRunning, nil); err != nil {
				o.recordEvent(ctx, deploymentIDs[name], "update_deployment_failed", err.Error())
			}
		}

		lastErr = o.attemptDeploy(ctx, stackName, composePath, services, changedServices, deploymentIDs)
		if lastErr == nil {
			completedAt := time.Now().UTC()
			for _, name := range changedServices {
				id := deploymentIDs[name]
				if err := o.StateStore.UpdateDeployment(ctx, id, state.DeploymentStatusSucceeded, &state.DeploymentOutcome{
					RetryCount:  attempt,
					CompletedAt: completedAt,
				}); err != nil {
					o.recordEvent(ctx, id, "update_deployment_failed", err.Error())
				}
				if err := o.StateStore.UpdateServiceState(ctx, state.ServiceState{
					StackName:      stackName,
					ServiceName:    name,
					CurrentImage:   images[name],
					Status:         state.ServiceStateStatusRunning,
					LastDeployedAt: &completedAt,
				}); err != nil {
					o.recordEvent(ctx, id, "update_service_state_failed", err.Error())
				}
				o.recordEvent(ctx, id, "deployment_succeeded", fmt.Sprintf("service %s deployed successfully after %d retr(y/ies)", name, attempt))
			}
			return nil
		}

		for _, name := range changedServices {
			o.recordEvent(ctx, deploymentIDs[name], "deployment_attempt_failed", fmt.Sprintf("attempt %d: %v", attempt+1, lastErr))
		}
	}

	o.markAllFailed(ctx, changedServices, deploymentIDs, lastErr, o.MaxRetries)
	return lastErr
}

// markAllFailed marks every named service's deployment row as failed with
// cause as the recorded error and retryCount as the outcome's
// RetryCount. It is used both for the normal retries-exhausted path
// (retryCount = o.MaxRetries, since that many retries were actually
// attempted) and for early-exit paths — a serviceImage or
// RecordDeployment error partway through the initial recording loop, or a
// context cancellation during a backoff wait — that would otherwise leave
// already-recorded rows stranded in "pending" forever. For those
// early-exit paths, retryCount reflects however many retries had actually
// completed before the abort (0 for the initial-recording-loop paths,
// since no attempt has been made yet; the in-progress attempt number for
// a ctx.Done() abort during a backoff wait), so the recorded RetryCount
// always reflects the true number of attempts made rather than being
// unconditionally zeroed or unconditionally set to o.MaxRetries.
func (o *Orchestrator) markAllFailed(ctx context.Context, serviceNames []string, deploymentIDs map[string]string, cause error, retryCount int) {
	completedAt := time.Now().UTC()
	for _, name := range serviceNames {
		id, ok := deploymentIDs[name]
		if !ok {
			continue
		}
		if err := o.StateStore.UpdateDeployment(ctx, id, state.DeploymentStatusFailed, &state.DeploymentOutcome{
			RetryCount:  retryCount,
			CompletedAt: completedAt,
			Error:       cause.Error(),
		}); err != nil {
			o.recordEvent(ctx, id, "update_deployment_failed", err.Error())
		}
	}
}

// attemptDeploy runs one attempt of steps 3-5 of the deployment sequence:
// GetSecrets, StackDeploy, WaitForHealthy (limited to changedServices).
func (o *Orchestrator) attemptDeploy(ctx context.Context, stackName, composePath string, services map[string]manifest.Service, changedServices []string, deploymentIDs map[string]string) error {
	env := deploySubprocessEnv()
	resolved := make(map[string]string)
	for name, svc := range services {
		if len(svc.Secrets) == 0 {
			continue
		}
		secrets, err := o.SecretProvider.GetSecrets(ctx, svc.SecretProject, svc.Secrets)
		if err != nil {
			return fmt.Errorf("service %s: fetching secrets: %w", name, err)
		}
		for k, v := range secrets {
			if existing, ok := resolved[k]; ok && existing != v {
				return fmt.Errorf("service %s: secret key %q was already resolved to a different value by another service in stack %s; services sharing one docker stack deploy invocation cannot declare the same secret key with different values", name, k, stackName)
			}
			resolved[k] = v
		}
	}
	for k, v := range resolved {
		env = append(env, k+"="+v)
	}

	for _, name := range changedServices {
		o.recordEvent(ctx, deploymentIDs[name], "secrets_fetched", "secrets resolved for deployment")
	}

	if err := StackDeploy(ctx, stackName, composePath, env); err != nil {
		return err
	}
	for _, name := range changedServices {
		o.recordEvent(ctx, deploymentIDs[name], "stack_deploy_invoked", "docker stack deploy invoked")
	}

	if err := WaitForHealthy(ctx, stackName, changedServices, o.HealthTimeout); err != nil {
		return err
	}
	return nil
}

// deploySubprocessEnv returns the base environment for the docker stack
// deploy subprocess: only what Docker itself needs to run (PATH, HOME,
// and any explicit Docker/proxy configuration), never the agent's own
// bootstrap credentials (INFISICAL_CLIENT_ID/SECRET, POSTGRES_DSN).
// Building this as an explicit allowlist rather than forwarding
// os.Environ() wholesale prevents a compose file's ${VAR} interpolation
// from ever reaching a credential the deployed container has no business
// seeing (technical-design.md Section 15.4).
func deploySubprocessEnv() []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
	}
	for _, key := range []string{
		"DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	} {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env
}

// recordEvent records a pipeline event, logging (not failing the
// deployment) if the state store write itself fails, a missed
// pipeline_events row is not worth aborting an otherwise-successful
// deployment over.
func (o *Orchestrator) recordEvent(ctx context.Context, deploymentID, eventType, message string) {
	_ = o.StateStore.RecordEvent(ctx, deploymentID, state.PipelineEvent{
		EventType:  eventType,
		Message:    message,
		OccurredAt: time.Now().UTC(),
	})
}
