package oauth

// SAYWHAT-PATCH: auth-throttle

import (
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/auththrottle"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validTestCredential(username, password string) bool {
	return username == "user" && password == "secret"
}

// newThrottledTestServer mounts the OAuth routes and a protected /mcp that
// answers 204, all sharing limiter.
func newThrottledTestServer(t *testing.T, limiter *auththrottle.Limiter) *fiber.App {
	t.Helper()
	srv, err := New(Config{
		IssuerURL:   testIssuer,
		ResourceURL: testResource,
		StorageURI:  "file:" + filepath.ToSlash(filepath.Join(t.TempDir(), "oauth.db")),
		Throttle:    limiter,
	}, validTestCredential)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, srv.Close()) })

	app := fiber.New()
	srv.RegisterPublic(app)
	protected := app.Group("", srv.MCPAuthMiddleware(validTestCredential))
	protected.Post("/mcp", adaptor.HTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	return app
}

func signIn(t *testing.T, app *fiber.App, clientID, password string) *http.Response {
	t.Helper()
	sum := sha256.Sum256([]byte(strings.Repeat("b", 43)))
	return postForm(t, app, "/oauth/authorize", url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {testRedirect},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"resource":              {testResource},
		"scope":                 {"mcp"},
		"state":                 {"s"},
		"username":              {"user"},
		"password":              {password},
	})
}

func mcpBasic(t *testing.T, app *fiber.App, password string, header ...string) *http.Response {
	t.Helper()
	req := httptest.NewRequest("POST", "/mcp", nil)
	req.SetBasicAuth("user", password)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := app.Test(req)
	require.NoError(t, err)
	return resp
}

func TestAuthorizeThrottlesRepeatedWrongPasswords(t *testing.T) {
	app := newThrottledTestServer(t, auththrottle.New(auththrottle.DefaultConfig))
	clientID := registerTestClient(t, app)

	for i := 0; i < 5; i++ {
		assert.Equal(t, fiber.StatusUnauthorized, signIn(t, app, clientID, "wrong").StatusCode)
	}
	resp := signIn(t, app, clientID, "wrong")
	assert.Equal(t, fiber.StatusTooManyRequests, resp.StatusCode)
	assert.Equal(t, "1", resp.Header.Get("Retry-After"))
	body, _ := io.ReadAll(resp.Body)
	assert.Contains(t, string(body), "Too many failed sign-in attempts")
	assert.Contains(t, string(body), `name="password"`, "the form is shown again")

	// While locked out the password is not even checked: the right one is refused too.
	resp = signIn(t, app, clientID, "secret")
	assert.Equal(t, fiber.StatusTooManyRequests, resp.StatusCode)
	assert.Empty(t, resp.Header.Get("Location"))
}

func TestAuthorizeSuccessResetsTheThrottle(t *testing.T) {
	app := newThrottledTestServer(t, auththrottle.New(auththrottle.DefaultConfig))
	clientID := registerTestClient(t, app)

	for i := 0; i < 4; i++ {
		assert.Equal(t, fiber.StatusUnauthorized, signIn(t, app, clientID, "wrong").StatusCode)
	}
	assert.Equal(t, fiber.StatusFound, signIn(t, app, clientID, "secret").StatusCode)
	for i := 0; i < 5; i++ {
		assert.Equal(t, fiber.StatusUnauthorized, signIn(t, app, clientID, "wrong").StatusCode,
			"five free failures again after a success")
	}
}

func TestMCPBasicIsThrottledWithRetryAfter(t *testing.T) {
	app := newThrottledTestServer(t, auththrottle.New(auththrottle.DefaultConfig))
	for i := 0; i < 5; i++ {
		assert.Equal(t, fiber.StatusUnauthorized, mcpBasic(t, app, "wrong").StatusCode)
	}
	resp := mcpBasic(t, app, "secret")
	assert.Equal(t, fiber.StatusTooManyRequests, resp.StatusCode)
	assert.Equal(t, "1", resp.Header.Get("Retry-After"))
}

func TestSignInAndMCPBasicShareOneBudget(t *testing.T) {
	app := newThrottledTestServer(t, auththrottle.New(auththrottle.DefaultConfig))
	clientID := registerTestClient(t, app)

	for i := 0; i < 3; i++ {
		assert.Equal(t, fiber.StatusUnauthorized, signIn(t, app, clientID, "wrong").StatusCode)
	}
	for i := 0; i < 2; i++ {
		assert.Equal(t, fiber.StatusUnauthorized, mcpBasic(t, app, "wrong").StatusCode)
	}
	assert.Equal(t, fiber.StatusTooManyRequests, signIn(t, app, clientID, "wrong").StatusCode)
	assert.Equal(t, fiber.StatusTooManyRequests, mcpBasic(t, app, "wrong").StatusCode)
}

func TestMCPRefusesBasicFromFunnel(t *testing.T) {
	limiter := auththrottle.New(auththrottle.DefaultConfig)
	app := newThrottledTestServer(t, limiter)

	resp := mcpBasic(t, app, "secret", "Tailscale-Funnel-Request", "?1")
	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode, "the right password is refused from the internet")
	challenges := resp.Header.Values("WWW-Authenticate")
	require.NotEmpty(t, challenges)
	assert.Contains(t, challenges[0], "Bearer resource_metadata=")
	for _, challenge := range challenges {
		assert.NotContains(t, challenge, "Basic", "Basic is not offered to a Funnel client")
	}
	assert.Equal(t, 0, limiter.Len(), "a refused Funnel Basic attempt never reaches the password check")
}

func TestMCPChallengeOmitsBasicForFunnelOnly(t *testing.T) {
	app := newThrottledTestServer(t, auththrottle.New(auththrottle.DefaultConfig))

	req := httptest.NewRequest("POST", "/mcp", nil)
	req.Header.Set("Tailscale-Funnel-Request", "?1")
	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)
	assert.NotContains(t, strings.Join(resp.Header.Values("WWW-Authenticate"), "\n"), "Basic")

	resp, err = app.Test(httptest.NewRequest("POST", "/mcp", nil))
	require.NoError(t, err)
	assert.Contains(t, strings.Join(resp.Header.Values("WWW-Authenticate"), "\n"), `Basic realm="GOWA MCP"`)
}

func TestMCPAcceptsBasicFromTheTailnet(t *testing.T) {
	app := newThrottledTestServer(t, auththrottle.New(auththrottle.DefaultConfig))
	// tailscale serve (tailnet, :9443) sends identity headers but never
	// Tailscale-Funnel-Request.
	resp := mcpBasic(t, app, "secret", "Tailscale-User-Login", "someone@example.com")
	assert.Equal(t, fiber.StatusNoContent, resp.StatusCode)
}
