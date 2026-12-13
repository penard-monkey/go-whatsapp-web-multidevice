package cmd

// SAYWHAT-PATCH: auth-throttle

import (
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/auththrottle"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// freshAuthThrottle gives the test its own process limiter, so failures from
// other tests (all from the same test peer address) do not leak in or out.
func freshAuthThrottle(t *testing.T) {
	t.Helper()
	old := authThrottle
	authThrottle = auththrottle.New(auththrottle.DefaultConfig)
	t.Cleanup(func() { authThrottle = old })
}

func doBasic(t *testing.T, app *fiber.App, method, path, password string) (int, string, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if password != "" {
		req.SetBasicAuth("user", password)
	}
	resp, err := app.Test(req)
	require.NoError(t, err)
	return resp.StatusCode, resp.Header.Get(fiber.HeaderRetryAfter), resp.Header.Get(fiber.HeaderWWWAuthenticate)
}

func TestRESTBasicAuthIsThrottled(t *testing.T) {
	freshAuthThrottle(t)
	app := fiber.New()
	app.Use(newBasicAuthMiddleware(basicAuthAccounts{"user": "secret"}))
	app.Get("/app/status", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })

	for i := 0; i < 5; i++ {
		status, _, challenge := doBasic(t, app, "GET", "/app/status", "wrong")
		assert.Equal(t, fiber.StatusUnauthorized, status)
		assert.Equal(t, `Basic realm="Restricted", charset="UTF-8"`, challenge, "fiber's usual challenge is unchanged")
	}
	status, retryAfter, challenge := doBasic(t, app, "GET", "/app/status", "secret")
	assert.Equal(t, fiber.StatusTooManyRequests, status, "locked out: even the right password is not checked")
	assert.Equal(t, "1", retryAfter)
	assert.Empty(t, challenge)
}

func TestRESTRequestsWithoutCredentialsAreNotCounted(t *testing.T) {
	freshAuthThrottle(t)
	app := fiber.New()
	app.Use(newBasicAuthMiddleware(basicAuthAccounts{"user": "secret"}))
	app.Get("/", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })

	for i := 0; i < 20; i++ {
		status, _, _ := doBasic(t, app, "GET", "/", "")
		assert.Equal(t, fiber.StatusUnauthorized, status)
	}
	assert.Equal(t, 0, authThrottle.Len(), "a browser's first, credential-less request is not a failure")
	status, _, _ := doBasic(t, app, "GET", "/", "secret")
	assert.Equal(t, fiber.StatusOK, status)
}

func TestRESTBasicSuccessResetsTheThrottle(t *testing.T) {
	freshAuthThrottle(t)
	app := fiber.New()
	app.Use(newBasicAuthMiddleware(basicAuthAccounts{"user": "secret"}))
	app.Get("/", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })

	for i := 0; i < 4; i++ {
		status, _, _ := doBasic(t, app, "GET", "/", "wrong")
		require.Equal(t, fiber.StatusUnauthorized, status)
	}
	status, _, _ := doBasic(t, app, "GET", "/", "secret")
	require.Equal(t, fiber.StatusOK, status)
	assert.Equal(t, 0, authThrottle.Len())
}

// The process has one budget: failures on the REST API count against MCP
// Basic Auth and the OAuth sign-in form too.
func TestRESTAndOAuthMCPShareTheProcessLimiter(t *testing.T) {
	freshAuthThrottle(t)
	oldMCP, oldOAuth, oldURI := config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI
	oldIssuer, oldResource := config.McpOAuthIssuerURL, config.McpOAuthResourceURL
	t.Cleanup(func() {
		config.McpEnabled, config.McpOAuthEnabled, config.McpOAuthDBURI = oldMCP, oldOAuth, oldURI
		config.McpOAuthIssuerURL, config.McpOAuthResourceURL = oldIssuer, oldResource
	})
	config.McpEnabled, config.McpOAuthEnabled = true, true
	config.McpOAuthIssuerURL = "https://gowa.example.com"
	config.McpOAuthResourceURL = "https://gowa.example.com/mcp"
	config.McpOAuthDBURI = "file:" + filepath.ToSlash(filepath.Join(t.TempDir(), "oauth.db"))

	accounts := basicAuthAccounts{"user": "secret"}
	app := fiber.New()
	srv, registered, err := registerMcpOAuth(app, nil, accounts)
	require.NoError(t, err)
	require.True(t, registered)
	t.Cleanup(func() { require.NoError(t, srv.Close()) })
	app.Use(newBasicAuthMiddleware(accounts))
	app.Get("/app/status", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })

	for i := 0; i < 5; i++ {
		status, _, _ := doBasic(t, app, "GET", "/app/status", "wrong")
		require.Equal(t, fiber.StatusUnauthorized, status)
	}
	status, retryAfter, _ := doBasic(t, app, "POST", "/mcp", "secret")
	assert.Equal(t, fiber.StatusTooManyRequests, status)
	assert.Equal(t, "1", retryAfter)
}
