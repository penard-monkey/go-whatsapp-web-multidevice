// Package auththrottle limits password guessing against gowa's Basic Auth
// accounts. SAYWHAT-PATCH: auth-throttle.
//
// One Limiter is shared by every surface that checks an APP_BASIC_AUTH
// password — the OAuth sign-in form, Basic Auth on /mcp, and Basic Auth on the
// REST API — so a guesser gets one budget, not one per endpoint.
//
// The model is a lockout, not a sleep: a locked-out client is answered at once
// with 429 and Retry-After, and its password is not checked. A sleeping delay
// would pin a goroutine per attempt and is bypassed by opening more
// connections; a lockout is not.
//
// Every attempt counts as a failure when it starts (Begin) and is forgiven
// when it succeeds (Succeeded). That way concurrent attempts from one client
// cannot all slip past the check before any of them is recorded.
package auththrottle

import (
	"container/list"
	"math"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/sirupsen/logrus"
)

// Config is the throttling policy.
type Config struct {
	// Window is how long failures are remembered, counted from the first.
	Window time.Duration
	// FreeFailures a client may make before backoff starts.
	FreeFailures int
	// BaseDelay doubles with every failure past FreeFailures, up to MaxDelay.
	BaseDelay time.Duration
	MaxDelay  time.Duration
	// MaxFailures in one Window locks the client out until the Window ends.
	MaxFailures int
	// GlobalFailures across all clients in one Window put every client under
	// pressure: their FreeFailures drop to PressureFreeFailures. A distributed
	// guesser then gets one free try per address. A client with the right
	// password still gets in on the first try, so this cannot lock out the
	// owner the way a global lockout would.
	GlobalFailures       int
	PressureFreeFailures int
	// MaxClients bounds memory: the least recently seen client is forgotten.
	MaxClients int
}

// DefaultConfig: 5 free failures, then 1s, 2s, 4s … 60s between tries; 20
// failures in 15 minutes lock the address out for the rest of the window;
// 100 failures in 15 minutes across everyone cut the free tries to 1.
var DefaultConfig = Config{
	Window:               15 * time.Minute,
	FreeFailures:         5,
	BaseDelay:            time.Second,
	MaxDelay:             time.Minute,
	MaxFailures:          20,
	GlobalFailures:       100,
	PressureFreeFailures: 1,
	MaxClients:           10000,
}

type client struct {
	key         string
	failures    int
	windowStart time.Time
	lastFailure time.Time
}

// Limiter tracks failed password attempts per client address.
type Limiter struct {
	cfg Config
	now func() time.Time

	mu      sync.Mutex
	clients map[string]*list.Element
	lru     *list.List // front = most recently seen

	globalFailures    int
	globalWindowStart time.Time
}

// New returns a Limiter with cfg's policy.
func New(cfg Config) *Limiter {
	return &Limiter{
		cfg:     cfg,
		now:     time.Now,
		clients: make(map[string]*list.Element),
		lru:     list.New(),
	}
}

// SetClock replaces the time source; for tests.
func (l *Limiter) SetClock(now func() time.Time) { l.now = now }

// Begin is called before a password is checked. If the client is locked out
// it returns ok=false and how long until it may try again; nothing is checked
// or recorded. Otherwise the attempt is recorded as a failure, which
// Succeeded forgives.
func (l *Limiter) Begin(key string) (retryAfter time.Duration, ok bool) {
	if l == nil {
		return 0, true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()

	if l.globalWindowStart.IsZero() || now.Sub(l.globalWindowStart) >= l.cfg.Window {
		l.globalFailures, l.globalWindowStart = 0, now
	}

	c := l.touch(key)
	if !c.windowStart.IsZero() && now.Sub(c.windowStart) >= l.cfg.Window {
		c.failures, c.windowStart, c.lastFailure = 0, time.Time{}, time.Time{}
	}

	if wait := l.lockedFor(c, now); wait > 0 {
		return wait, false
	}

	if c.failures == 0 {
		c.windowStart = now
	}
	c.failures++
	c.lastFailure = now
	l.globalFailures++
	return 0, true
}

// Succeeded forgives the attempt Begin recorded and clears the client's
// failures: the right password ends the backoff.
func (l *Limiter) Succeeded(key string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.clients[key]; ok {
		l.lru.Remove(e)
		delete(l.clients, key)
	}
	if l.globalFailures > 0 {
		l.globalFailures--
	}
}

func (l *Limiter) lockedFor(c *client, now time.Time) time.Duration {
	if c.failures == 0 {
		return 0
	}
	if c.failures >= l.cfg.MaxFailures {
		return ceilSecond(c.windowStart.Add(l.cfg.Window).Sub(now))
	}
	free := l.cfg.FreeFailures
	if l.globalFailures >= l.cfg.GlobalFailures && l.cfg.PressureFreeFailures < free {
		free = l.cfg.PressureFreeFailures
	}
	if c.failures < free {
		return 0
	}
	delay := l.cfg.MaxDelay
	if shift := c.failures - free; shift < 62 {
		if d := l.cfg.BaseDelay * time.Duration(int64(1)<<shift); d > 0 && d < l.cfg.MaxDelay {
			delay = d
		}
	}
	return ceilSecond(c.lastFailure.Add(delay).Sub(now))
}

func (l *Limiter) touch(key string) *client {
	if e, ok := l.clients[key]; ok {
		l.lru.MoveToFront(e)
		return e.Value.(*client)
	}
	for l.cfg.MaxClients > 0 && l.lru.Len() >= l.cfg.MaxClients {
		oldest := l.lru.Back()
		l.lru.Remove(oldest)
		delete(l.clients, oldest.Value.(*client).key)
	}
	c := &client{key: key}
	l.clients[key] = l.lru.PushFront(c)
	return c
}

// Len reports how many clients are tracked; for tests.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lru.Len()
}

// ceilSecond rounds a positive wait up to whole seconds (what Retry-After
// carries) so a client that honours it is not refused again by a fraction.
func ceilSecond(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	return time.Duration(math.Ceil(d.Seconds())) * time.Second
}

// RetryAfterSeconds is the Retry-After header value for a wait.
func RetryAfterSeconds(d time.Duration) int {
	s := int(ceilSecond(d) / time.Second)
	if s < 1 {
		s = 1
	}
	return s
}

// ClientIP is the address to throttle. gowa may sit behind a proxy on the
// same host (tailscaled serve/funnel, which overwrites X-Forwarded-For with
// the real client address), so X-Forwarded-For is used — its last entry, the
// one the nearest proxy appended — only when the TCP peer is loopback. From
// any other peer the header is ignored: it would let a client pick its own
// bucket.
func ClientIP(c fiber.Ctx) string {
	peer := c.RequestCtx().RemoteIP()
	if peer != nil && peer.IsLoopback() {
		if xff := strings.TrimSpace(c.Get(fiber.HeaderXForwardedFor)); xff != "" {
			last := xff
			if i := strings.LastIndexByte(xff, ','); i >= 0 {
				last = xff[i+1:]
			}
			if ip := net.ParseIP(strings.TrimSpace(last)); ip != nil {
				return ip.String()
			}
		}
	}
	if peer == nil {
		return ""
	}
	return peer.String()
}

// LogThrottled records a refused attempt. surface names the endpoint
// ("oauth-authorize", "mcp-basic", "rest-basic").
func LogThrottled(surface, ip, username string, retryAfter time.Duration) {
	logrus.WithFields(logrus.Fields{
		"surface":     surface,
		"ip":          ip,
		"username":    username,
		"retry_after": RetryAfterSeconds(retryAfter),
	}).Warn("auth-throttle: too many failed password attempts; refused without checking")
}

// FunnelRequest reports whether tailscaled marked the request as arriving
// through Tailscale Funnel, i.e. from the public internet. tailscaled deletes
// any copy of this header a client sends and sets it only on Funnel traffic.
// A non-proxied client could send it itself, but that can only cost it access,
// never gain it.
func FunnelRequest(c fiber.Ctx) bool {
	return c.Get("Tailscale-Funnel-Request") != ""
}
