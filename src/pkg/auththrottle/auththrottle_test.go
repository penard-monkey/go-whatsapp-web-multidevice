package auththrottle

import (
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestLimiter(cfg Config) (*Limiter, *fakeClock) {
	clock := &fakeClock{t: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
	l := New(cfg)
	l.SetClock(clock.now)
	return l, clock
}

// fail makes n consecutive failed attempts, each allowed.
func fail(t *testing.T, l *Limiter, key string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		_, ok := l.Begin(key)
		require.True(t, ok, "attempt %d should be allowed", i+1)
	}
}

func TestFiveFreeFailuresThenExponentialBackoff(t *testing.T) {
	l, clock := newTestLimiter(DefaultConfig)
	fail(t, l, "203.0.113.7", 5)

	for _, want := range []time.Duration{1, 2, 4, 8, 16, 32} {
		wait, ok := l.Begin("203.0.113.7")
		require.False(t, ok)
		assert.Equal(t, want*time.Second, wait)
		clock.advance(wait)
		_, ok = l.Begin("203.0.113.7")
		require.True(t, ok, "allowed once the %v backoff has passed", want*time.Second)
	}
}

func TestBackoffIsCappedAtMaxDelay(t *testing.T) {
	cfg := DefaultConfig
	cfg.MaxFailures = 1000
	cfg.Window = 24 * time.Hour
	l, clock := newTestLimiter(cfg)
	for i := 0; i < 30; i++ {
		if wait, ok := l.Begin("k"); !ok {
			clock.advance(wait)
			_, ok = l.Begin("k")
			require.True(t, ok)
		}
	}
	wait, ok := l.Begin("k")
	require.False(t, ok)
	assert.Equal(t, time.Minute, wait)
}

func TestTwentyFailuresLockOutUntilTheWindowEnds(t *testing.T) {
	l, clock := newTestLimiter(DefaultConfig)
	start := clock.t
	failures := 0
	for failures < 20 {
		if wait, ok := l.Begin("k"); ok {
			failures++
		} else {
			clock.advance(wait)
		}
	}
	wait, ok := l.Begin("k")
	require.False(t, ok)
	assert.Equal(t, start.Add(15*time.Minute).Sub(clock.t).Round(time.Second), wait.Round(time.Second))
	assert.Greater(t, wait, time.Minute, "past 20 failures the lockout is the rest of the window, not the backoff")

	clock.t = start.Add(15 * time.Minute)
	_, ok = l.Begin("k")
	assert.True(t, ok, "a new window starts clean")
}

func TestSuccessClearsTheBackoff(t *testing.T) {
	l, clock := newTestLimiter(DefaultConfig)
	fail(t, l, "k", 5)
	_, ok := l.Begin("k")
	require.False(t, ok)

	clock.advance(time.Second)
	_, ok = l.Begin("k")
	require.True(t, ok)
	l.Succeeded("k")

	fail(t, l, "k", 5) // five free failures again
}

func TestBlockedAttemptsDoNotExtendTheLockout(t *testing.T) {
	l, clock := newTestLimiter(DefaultConfig)
	fail(t, l, "k", 5)
	for i := 0; i < 50; i++ {
		_, ok := l.Begin("k")
		require.False(t, ok)
	}
	clock.advance(time.Second)
	_, ok := l.Begin("k")
	assert.True(t, ok, "refused attempts are not counted as failures")
}

func TestClientsAreThrottledIndependently(t *testing.T) {
	l, _ := newTestLimiter(DefaultConfig)
	fail(t, l, "a", 5)
	_, ok := l.Begin("a")
	require.False(t, ok)
	fail(t, l, "b", 5)
}

func TestGlobalPressureLeavesOneFreeTryPerAddress(t *testing.T) {
	l, _ := newTestLimiter(DefaultConfig)
	for i := 0; i < 100; i++ {
		fail(t, l, fmt.Sprintf("198.51.100.%d", i), 1)
	}

	// A fresh address still gets its first try: the owner is never locked out
	// by someone else's failures...
	_, ok := l.Begin("192.0.2.1")
	require.True(t, ok)
	// ...but under pressure, backoff starts after one failure, not five.
	wait, ok := l.Begin("192.0.2.1")
	require.False(t, ok)
	assert.Equal(t, time.Second, wait)
}

func TestGlobalPressureEndsWithTheWindow(t *testing.T) {
	l, clock := newTestLimiter(DefaultConfig)
	for i := 0; i < 100; i++ {
		fail(t, l, fmt.Sprintf("198.51.100.%d", i), 1)
	}
	clock.advance(15 * time.Minute)
	fail(t, l, "192.0.2.1", 5)
}

func TestTrackedClientsAreBoundedLRU(t *testing.T) {
	cfg := DefaultConfig
	cfg.MaxClients = 3
	l, _ := newTestLimiter(cfg)
	fail(t, l, "a", 5)
	fail(t, l, "b", 1)
	fail(t, l, "c", 1)
	_, ok := l.Begin("a") // touches a: now most recent
	require.False(t, ok)
	fail(t, l, "d", 1) // evicts b, the least recently seen
	assert.Equal(t, 3, l.Len())

	_, ok = l.Begin("a")
	assert.False(t, ok, "a recently seen client is kept")
	for i := 0; i < 10000; i++ {
		l.Begin(fmt.Sprintf("x%d", i))
	}
	assert.Equal(t, 3, l.Len())
}

func TestConcurrentAttemptsCannotOvershootTheFreeFailures(t *testing.T) {
	l, _ := newTestLimiter(DefaultConfig)
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := l.Begin("k"); ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, int32(5), allowed.Load())
}

func TestNilLimiterAllowsEverything(t *testing.T) {
	var l *Limiter
	_, ok := l.Begin("k")
	assert.True(t, ok)
	l.Succeeded("k")
}

func TestRetryAfterSecondsRoundsUp(t *testing.T) {
	assert.Equal(t, 1, RetryAfterSeconds(0))
	assert.Equal(t, 1, RetryAfterSeconds(200*time.Millisecond))
	assert.Equal(t, 2, RetryAfterSeconds(1100*time.Millisecond))
	assert.Equal(t, 60, RetryAfterSeconds(time.Minute))
}

func clientIPFor(t *testing.T, peer string, xff string) string {
	t.Helper()
	app := fiber.New()
	fctx := &fasthttp.RequestCtx{}
	fctx.Init(&fasthttp.Request{}, &net.TCPAddr{IP: net.ParseIP(peer), Port: 51000}, nil)
	if xff != "" {
		fctx.Request.Header.Set(fiber.HeaderXForwardedFor, xff)
	}
	c := app.AcquireCtx(fctx)
	defer app.ReleaseCtx(c)
	return ClientIP(c)
}

func TestClientIPTrustsXForwardedForOnlyFromLoopback(t *testing.T) {
	// tailscaled on the same host: the real client is in X-Forwarded-For.
	assert.Equal(t, "203.0.113.9", clientIPFor(t, "127.0.0.1", "203.0.113.9"))
	assert.Equal(t, "fd7a:115c:a1e0::1", clientIPFor(t, "::1", "fd7a:115c:a1e0::1"))
	// A chain: the last entry is the one the nearest (local) proxy added.
	assert.Equal(t, "203.0.113.9", clientIPFor(t, "127.0.0.1", "10.0.0.1, 203.0.113.9"))
	// From anywhere else the header is the client's own claim: ignored.
	assert.Equal(t, "192.168.1.20", clientIPFor(t, "192.168.1.20", "203.0.113.9"))
	// No header, or garbage: the peer.
	assert.Equal(t, "127.0.0.1", clientIPFor(t, "127.0.0.1", ""))
	assert.Equal(t, "127.0.0.1", clientIPFor(t, "127.0.0.1", "not-an-ip"))
}
