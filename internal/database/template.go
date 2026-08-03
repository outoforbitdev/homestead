package database

import "fmt"

// ComposeYAML returns a single-service Docker Compose spec for a
// Postgres 16 cluster container (technical-design.md Section 12.1's
// built-in template, the only supported engine/version combination in
// Phase 1). POSTGRES_PASSWORD is interpolated from the deploy
// subprocess's environment via ${POSTGRES_PASSWORD}, never embedded
// literally in this generated file, matching this project's "secrets
// injected via subprocess environment only" pattern. The named volume is
// created once by the first "docker stack deploy" and persists across
// every subsequent redeploy of the same stack, since Swarm never removes
// a stack's volumes on update, only on "docker stack rm" (an explicit,
// separate operation, not implemented until a later milestone's cluster
// removal work, technical-design.md Section 12.4). clusterName must
// already be validated/safe (see ValidateIdentifierComponent).
func ComposeYAML(clusterName string) string {
	network := ClusterNetworkName(clusterName)
	return fmt.Sprintf(`services:
  %s:
    image: postgres:16
    environment:
      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}
    volumes:
      - %s_data:/var/lib/postgresql/data
    networks:
      - %s
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U postgres"]
      interval: 5s
      timeout: 5s
      retries: 5
    deploy:
      replicas: 1

networks:
  %s:
    external: true

volumes:
  %s_data:
`, clusterName, clusterName, network, network, clusterName)
}
