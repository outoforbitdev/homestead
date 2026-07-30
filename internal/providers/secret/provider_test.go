// internal/providers/secret/provider_test.go
package secret

import (
	"context"
	"testing"
)

// fakeSecretProvider exists only to confirm SecretProvider's method set is
// satisfiable as declared.
type fakeSecretProvider struct {
	stored map[string]string
}

func (f *fakeSecretProvider) GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error) {
	result := make(map[string]string, len(keys))
	for _, k := range keys {
		result[k] = f.stored[projectRef+"/"+k]
	}
	return result, nil
}

func (f *fakeSecretProvider) SetSecret(ctx context.Context, projectRef string, key string, value string) error {
	if f.stored == nil {
		f.stored = make(map[string]string)
	}
	f.stored[projectRef+"/"+key] = value
	return nil
}

var _ SecretProvider = (*fakeSecretProvider)(nil)

func TestFakeSecretProvider_SetThenGet(t *testing.T) {
	var p SecretProvider = &fakeSecretProvider{}
	ctx := context.Background()

	if err := p.SetSecret(ctx, "myproject", "API_KEY", "shh"); err != nil {
		t.Fatalf("SetSecret() returned unexpected error: %v", err)
	}

	got, err := p.GetSecrets(ctx, "myproject", []string{"API_KEY"})
	if err != nil {
		t.Fatalf("GetSecrets() returned unexpected error: %v", err)
	}
	if got["API_KEY"] != "shh" {
		t.Errorf("GetSecrets()[API_KEY] = %q, want %q", got["API_KEY"], "shh")
	}
}
