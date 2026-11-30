package companion

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// "Connect to a server" in a profile's panel opens the standalone connect
// screen: the Companion starts it through the hook and returns its address.
func TestConnectScreenEndpointReturnsTheStandaloneAddress(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("AGENTPORT_CONFIG_DIR", t.TempDir())
	calls := 0
	fail := false
	control, err := StartControlWith(ControlOptions{
		Profile: "panel",
		Status:  func() any { return map[string]any{} },
		Stop:    func() {},
		ConnectScreen: func() (string, error) {
			calls++
			if fail {
				return "", errors.New("no")
			}
			return "http://127.0.0.1:1/connect/token/", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	base := ViewURL(control.State)
	post := func(contentType string) (int, string) {
		request, _ := http.NewRequest(http.MethodPost, base+"api/connect-screen", strings.NewReader("{}"))
		request.Header.Set("Content-Type", contentType)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(body)
	}
	if code, _ := post("text/plain"); code != http.StatusForbidden || calls != 0 {
		t.Fatalf("a form post = %d (calls %d)", code, calls)
	}
	if code, body := post("application/json"); code != http.StatusOK || !strings.Contains(body, `"url":"http://127.0.0.1:1/connect/token/"`) {
		t.Fatalf("connect screen = %d %s", code, body)
	}
	fail = true
	if code, _ := post("application/json"); code != http.StatusBadGateway {
		t.Fatalf("a failed start = %d", code)
	}
}
