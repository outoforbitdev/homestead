//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/docker"
)

// skipUnlessSwarmActiveForClusterTest mirrors the same-named helper
// already used by test/e2e/swarm_test.go and test/e2e/deployment_test.go.
func skipUnlessSwarmActiveForClusterTest(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH")
	}
	if err := docker.VerifySwarmActive(context.Background()); err != nil {
		t.Skipf("docker swarm not active in this environment, skipping: %v", err)
	}
}

// clusterManifestYAML declares one database_clusters: entry with an owner
// grant ("myapp/api") and a read-only grant ("analytics/reporting"), plus
// two minimal stacks: entries ("myapp"/"api", "analytics"/"reporting")
// whose sole purpose is satisfying internal/manifest/compose.go's
// ValidateComposeReferences (technical-design.md Section 9.4), which
// requires every access[].grants entry to name a service that actually
// exists in stacks:. Milestone 9's consumer-injection logic (wiring a
// database credential into a deployed service) does not exist yet, so
// these two stacks are deployed by Milestone 7's dispatcher as ordinary,
// database-unaware application stacks; they exist only to make the grant
// references valid, not to exercise any database-to-stack wiring. This
// still faithfully proves this milestone's real acceptance criteria:
// cluster/database/role/credential provisioning is driven entirely by the
// database_clusters: entry itself, with no actual database-to-application
// wiring involved.
func clusterManifestYAML(clusterName string) string {
	return fmt.Sprintf(`version: "1"
database_clusters:
  - name: %s
    engine: postgres
    version: "16"
    databases:
      - name: myapp
        access:
          - tier: owner
            grants:
              - myapp/api
          - tier: read_only
            grants:
              - analytics/reporting
stacks:
  - name: myapp
    compose: stacks/myapp.yml
    services:
      api:
        type: application
        secret_project: e2e
        secrets: []
  - name: analytics
    compose: stacks/analytics.yml
    services:
      reporting:
        type: application
        secret_project: e2e
        secrets: []
`, clusterName)
}

// clusterTestComposeYAML returns a minimal, valid Docker Compose file
// declaring one nginx service named serviceName. This is the same shape as
// deployment_test.go's nginxComposeYAML, parameterized on service name
// (nginxComposeYAML hardcodes a service named "web", which would not
// satisfy ValidateComposeReferences against this test's manifest, whose
// stacks: entries declare services named "api" and "reporting" to match
// the database_clusters: grants they stand in for).
func clusterTestComposeYAML(serviceName, tag string) string {
	return fmt.Sprintf(`services:
  %s:
    image: nginx:%s
    deploy:
      replicas: 1
      update_config:
        order: start-first
        failure_action: rollback
`, serviceName, tag)
}

// TestE2E_ProvisionsClusterDatabaseAndRoles exercises Milestone 8's
// acceptance criteria: the agent provisions a real Postgres 16 cluster
// container, its dedicated network, its logical database, and one owner
// plus one read-only role, each with a distinct generated credential
// stored in Infisical, purely from a database_clusters: manifest entry
// (no application stack needed to exist).
func TestE2E_ProvisionsClusterDatabaseAndRoles(t *testing.T) {
	skipUnlessSwarmActiveForClusterTest(t)

	// Kept short and hyphen-free deliberately:
	//   - internal/database/template.go's ComposeYAML names the cluster's
	//     single service the same as the stack itself, so Docker Swarm's
	//     qualified "<stack>_<service>" name doubles clusterName plus one
	//     separator character. Docker rejects any service name over 63
	//     characters ("name must be 63 characters or fewer"), so
	//     clusterName must stay under 31 characters for the qualified name
	//     to fit; "homestead-e2e-cluster-<19-digit UnixNano>" (43 chars)
	//     does not.
	//   - internal/database/identifiers.go's AdminCredentialKey/
	//     GranteeCredentialKey normalize the cluster name via sqlSafeName
	//     (hyphens -> underscores) before uppercasing it into an Infisical
	//     key. A hyphenated clusterName would make this test's own key
	//     lookups (strings.ToUpper(clusterName)+"_ADMIN_URL", with hyphens
	//     preserved) disagree with the key the agent actually wrote.
	//     Using underscores from the start avoids the mismatch entirely.
	clusterName := fmt.Sprintf("e2e_db_%d", time.Now().UnixNano())
	networkName := "homestead_cluster_" + clusterName
	t.Cleanup(func() {
		exec.Command("docker", "stack", "rm", clusterName).Run()
		exec.Command("docker", "network", "rm", networkName).Run()
		// Milestone 7's dispatcher deploys the two stub stacks: entries
		// below as ordinary application stacks (Milestone 9's
		// consumer-injection logic doesn't exist yet, so nothing wires a
		// database credential into them). Remove them too, or they'd leak
		// past this test the way an earlier Milestone 7 bug once did.
		exec.Command("docker", "stack", "rm", "myapp").Run()
		exec.Command("docker", "stack", "rm", "analytics").Run()
	})

	secretsServer := newFakeInfisicalServer(t, map[string]string{})

	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":         clusterManifestYAML(clusterName),
		"stacks/myapp.yml":     clusterTestComposeYAML("api", "1.25"),
		"stacks/analytics.yml": clusterTestComposeYAML("reporting", "1.25"),
	})

	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:           remoteDir,
		localPath:         t.TempDir(),
		sshKeyPath:        newSSHKey(t),
		pollInterval:      "1s",
		healthPort:        freePort(t),
		secretProviderURL: secretsServer.URL,
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)

	agent.waitForLine(t, fmt.Sprintf("cluster provisioning succeeded for %s", clusterName), 90*time.Second)

	if err := exec.Command("docker", "network", "inspect", networkName).Run(); err != nil {
		t.Errorf("docker network inspect %s failed, want the cluster's dedicated network to exist: %v", networkName, err)
	}

	containerID := strings.TrimSpace(dockerOutput(t, "ps", "-q", "--filter", "name="+clusterName+"_"+clusterName))
	if containerID == "" {
		t.Fatal("no running container found for the cluster")
	}

	// Read the admin credential the fake Infisical server received via
	// SetSecret, so this test can connect as admin without knowing the
	// password out of band (the fake server's newFakeInfisicalServer
	// helper accepts any credentials and serves back whatever was
	// written to it via SetSecret).
	adminPassword := fakeInfisicalStoredSecret(t, secretsServer, strings.ToUpper(clusterName)+"_ADMIN_URL")
	if adminPassword == "" {
		t.Fatal("admin credential was not written to the fake Infisical server")
	}

	dbCheck := dockerOutputWithEnv(t, []string{"PGPASSWORD=" + adminPassword}, "exec", "-i", containerID, "psql", "-U", "postgres", "-tAc", "SELECT 1 FROM pg_database WHERE datname = 'myapp';")
	if strings.TrimSpace(dbCheck) == "" {
		t.Error("logical database \"myapp\" does not exist")
	}

	ownerRoleCheck := dockerOutputWithEnv(t, []string{"PGPASSWORD=" + adminPassword}, "exec", "-i", containerID, "psql", "-U", "postgres", "-tAc", "SELECT 1 FROM pg_roles WHERE rolname = 'myapp_owner';")
	if strings.TrimSpace(ownerRoleCheck) == "" {
		t.Error("owner role \"myapp_owner\" does not exist")
	}

	readOnlyRoleCheck := dockerOutputWithEnv(t, []string{"PGPASSWORD=" + adminPassword}, "exec", "-i", containerID, "psql", "-U", "postgres", "-tAc", "SELECT 1 FROM pg_roles WHERE rolname = 'myapp_analytics_reporting';")
	if strings.TrimSpace(readOnlyRoleCheck) == "" {
		t.Error("read-only role \"myapp_analytics_reporting\" does not exist")
	}

	ownerPassword := fakeInfisicalStoredSecret(t, secretsServer, strings.ToUpper(clusterName)+"_MYAPP_MYAPP_API_URL")
	readOnlyPassword := fakeInfisicalStoredSecret(t, secretsServer, strings.ToUpper(clusterName)+"_MYAPP_ANALYTICS_REPORTING_URL")
	if ownerPassword == "" || readOnlyPassword == "" {
		t.Fatal("owner or read-only grantee credential was not written to the fake Infisical server")
	}
	if ownerPassword == readOnlyPassword {
		t.Error("owner and read-only grantee received the same generated password, want distinct passwords per grantee")
	}
}

func dockerOutput(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).Output()
	if err != nil {
		t.Fatalf("docker %v: %v", args, err)
	}
	return string(out)
}

func dockerOutputWithEnv(t *testing.T, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("docker", args...)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("docker %v: %v", args, err)
	}
	return string(out)
}
