package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testValue = "sk_test_51CLIsecretVALUEneverEchoed"

type captured struct {
	calls  int
	method string
	path   string
	auth   string
	body   map[string]string
}

func fakeAutopilot(t *testing.T) (*httptest.Server, *captured) {
	t.Helper()
	c := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.calls++
		c.method, c.path, c.auth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&c.body)
		parts := strings.Split(r.URL.Path, "/")
		resp := map[string]any{"service": parts[len(parts)-2], "name": parts[len(parts)-1], "kind": "value", "version": 1, "setBy": "u1"}
		if ref, ok := c.body["ref"]; ok {
			resp["kind"], resp["ref"] = "ref", ref
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("UIGRAPH_AUTOPILOT_URL", srv.URL)
	t.Setenv("UIGRAPH_ORG_ID", "org1")
	t.Setenv("UIGRAPH_USER_TOKEN", "user-token")
	return srv, c
}

func runSecrets(t *testing.T, stdin io.Reader, args ...string) (string, error) {
	t.Helper()
	secAutopilotURL, secOrg, secFrom = "", "", ""
	var out bytes.Buffer
	rootCmd.SetIn(stdin)
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetArgs(args)
	err := rootCmd.ExecuteContext(context.Background())
	t.Cleanup(func() { rootCmd.SetIn(nil); rootCmd.SetOut(nil); rootCmd.SetErr(nil) })
	if err != nil {
		out.WriteString(err.Error())
	}
	return out.String(), err
}

// The value can't come from argv: there is no flag for it, and an extra
// argument is refused without being repeated or sent anywhere.
func TestSetNeverTakesTheValueFromArgs(t *testing.T) {
	_, c := fakeAutopilot(t)
	if secretsSetCmd.Flags().Lookup("value") != nil {
		t.Fatal("set has a --value flag")
	}
	out, err := runSecrets(t, strings.NewReader(""), "secrets", "set", "billing", "STRIPE_TEST_KEY", testValue)
	if err == nil {
		t.Fatal("a value given as an argument was accepted")
	}
	if strings.Contains(out, testValue) {
		t.Fatalf("the argument was echoed: %s", out)
	}
	if c.calls != 0 {
		t.Fatal("a request was sent")
	}
	out, err = runSecrets(t, strings.NewReader(""), "secrets", "set", "billing", "STRIPE_TEST_KEY", "--value", testValue)
	if err == nil || strings.Contains(out, testValue) || c.calls != 0 {
		t.Fatalf("--value: %v %q calls=%d", err, out, c.calls)
	}
}

func TestSetReadsStdinAndDoesNotEcho(t *testing.T) {
	_, c := fakeAutopilot(t)
	out, err := runSecrets(t, strings.NewReader(testValue+"\n"), "secrets", "set", "billing", "STRIPE_TEST_KEY")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if c.method != "PUT" || c.path != "/api/v1/autopilot/orgs/org1/secrets/billing/STRIPE_TEST_KEY" ||
		c.auth != "Bearer user-token" || c.body["value"] != testValue {
		t.Fatalf("request: %+v", c)
	}
	if strings.Contains(out, testValue) {
		t.Fatalf("value echoed: %s", out)
	}
	if !strings.Contains(out, "Waiting for admin approval") {
		t.Fatalf("output: %s", out)
	}
}

func TestSetPromptsHiddenOnATerminal(t *testing.T) {
	_, c := fakeAutopilot(t)
	origTerm, origRead := stdinIsTerminal, readHidden
	t.Cleanup(func() { stdinIsTerminal, readHidden = origTerm, origRead })
	hidden := false
	stdinIsTerminal = func(io.Reader) bool { return true }
	readHidden = func(io.Reader) ([]byte, error) { hidden = true; return []byte(testValue), nil }

	out, err := runSecrets(t, strings.NewReader(""), "secrets", "set", "billing", "STRIPE_TEST_KEY")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !hidden || c.body["value"] != testValue {
		t.Fatalf("hidden=%v body=%v", hidden, c.body)
	}
	if !strings.Contains(out, "Paste value (input hidden):") || strings.Contains(out, testValue) {
		t.Fatalf("output: %q", out)
	}
}

func TestSetRefusesEmpty(t *testing.T) {
	_, c := fakeAutopilot(t)
	if _, err := runSecrets(t, strings.NewReader("\n"), "secrets", "set", "billing", "STRIPE_TEST_KEY"); err == nil || c.calls != 0 {
		t.Fatalf("empty value: %v calls=%d", err, c.calls)
	}
}

func TestLinkSendsAReference(t *testing.T) {
	_, c := fakeAutopilot(t)
	out, err := runSecrets(t, strings.NewReader(""), "secrets", "link", "billing", "STRIPE_TEST_KEY", "--from", "vault://ci/billing/stripe-test-key")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if c.body["ref"] != "vault://ci/billing/stripe-test-key" || c.body["value"] != "" {
		t.Fatalf("body: %v", c.body)
	}
	if _, err := runSecrets(t, strings.NewReader(""), "secrets", "link", "billing", "STRIPE_TEST_KEY"); err == nil {
		t.Fatal("link without --from accepted")
	}
}
