package paths

import (
	"strings"
	"testing"
)

func TestChildEnvStripsSecretsAndRedirectsTemp(t *testing.T) {
	t.Setenv("SKYFILES_TEST_TOKEN", "tok-value")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-value")
	t.Setenv("MY_API_KEY", "key-value")
	t.Setenv("SKYFILES_DEBUG", "1")
	t.Setenv("PLAIN_VISIBLE", "yes")
	layout := New(t.TempDir())
	env := ChildEnv(layout)
	joined := strings.Join(env, "\n")
	for _, leaked := range []string{"tok-value", "aws-value", "key-value"} {
		if strings.Contains(joined, leaked) {
			t.Fatalf("ChildEnv leaked secret value %q", leaked)
		}
	}
	for _, want := range []string{"SKYFILES_DEBUG=1", "PLAIN_VISIBLE=yes", "SKYFILES_HOME=" + layout.Root, "TMPDIR=" + layout.Tmp} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ChildEnv missing %q", want)
		}
	}
}
