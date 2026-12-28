package router

import (
	"bufio"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// Parent owns the mock upstream, child owns the Sub2API TLS listener.
// FD 3 carries only a loopback URL. Closing stdin drains the child and
// asserts exactly-once release of the user and account slots.
func startSkyBridge(t *testing.T, ctx context.Context, bin, upstream string) (string, func()) {
	t.Helper()
	reader, writer, e := os.Pipe()
	require.NoError(t, e)
	defer reader.Close()
	defer writer.Close()
	cmd := exec.CommandContext(ctx, bin, "-test.run=^TestSkydiveBridgeFixture$", "-test.timeout=75s", "-test.v")
	cmd.Env = []string{"SKY_TEST_UPSTREAM=" + upstream + "/v1", "PATH=/usr/bin:/bin", "TZ=UTC"}
	if os.Getenv("SKY_TEST_OAUTH") == "1" {
		cmd.Env = append(cmd.Env, "SKY_TEST_OAUTH=1")
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.ExtraFiles = []*os.File{writer}
	stop, e := cmd.StdinPipe()
	require.NoError(t, e)
	require.NoError(t, cmd.Start())
	writer.Close()
	closeBridge := sync.OnceFunc(func() {
		stop.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("Sub2API process: %v", err)
		}
	})
	t.Cleanup(closeBridge)
	line, e := bufio.NewReader(reader).ReadString('\n')
	require.NoError(t, e)
	u, e := url.Parse(line[:len(line)-1])
	require.NoError(t, e)
	require.Equal(t, "https", u.Scheme)
	require.Equal(t, "127.0.0.1", u.Hostname())
	require.NotEmpty(t, u.Port())
	return fmt.Sprintf("https://127.0.0.1:%s", u.Port()), closeBridge
}

func TestSkydiveGateways(t *testing.T) {
	for _, scenario := range []string{"accept", "workshop", "workshopApplied", "voice", "reject", "throttle", "linkLoss", "noPong", "heartbeat", "workerExit", "clientExit", "billRetry", "limit"} {
		t.Run(scenario, func(t *testing.T) {
			path := os.Getenv("SKY_SUB2_FIXTURE")
			if path == "" {
				t.Skip("requires the compiled Sub2API handler test binary")
			}
			runMedia(t, scenario, path)
		})
	}
}
