package web

import (
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/config"
)

func limiterServer(proxies ...string) *Server {
	return &Server{cfg: config.Config{TrustedProxies: proxies}, attempts: map[string][]time.Time{}}
}

func attemptFrom(s *Server, remote, realIP, scope string, limit int) bool {
	r := httptest.NewRequest("POST", "http://localhost:26820/api/v1/entries/x/comments", nil)
	r.RemoteAddr = remote
	if realIP != "" {
		r.Header.Set("X-Real-IP", realIP)
	}
	return s.attemptScoped(r, scope, limit)
}

func TestLimiterCountsEachClientWithinItsWindow(t *testing.T) {
	s := limiterServer()
	for i := range 3 {
		if !attemptFrom(s, "192.0.2.10:4000", "", "write", 3) {
			t.Fatal("allowed attempt refused", i)
		}
	}
	if attemptFrom(s, "192.0.2.10:4001", "", "write", 3) {
		t.Fatal("fourth attempt within the window accepted")
	}
	if !attemptFrom(s, "192.0.2.11:4000", "", "write", 3) || !attemptFrom(s, "192.0.2.10:4000", "", "login", 3) {
		t.Fatal("one client's budget limited another client or another scope")
	}
	// Attempts older than the window no longer count.
	key := "write:192.0.2.10"
	for i := range s.attempts[key] {
		s.attempts[key][i] = time.Now().Add(-limiterWindow - time.Second)
	}
	if !attemptFrom(s, "192.0.2.10:4000", "", "write", 3) || len(s.attempts[key]) != 1 {
		t.Fatal("expired attempts still counted", len(s.attempts[key]))
	}
}

// One IPv6 subscriber controls at least a /64; rotating addresses inside it
// must not reset the budget, while a different network keeps its own.
func TestLimiterGroupsIPv6ByNetwork(t *testing.T) {
	s := limiterServer()
	for i := range 5 {
		if !attemptFrom(s, "[2001:db8:1:2::"+strconv.Itoa(i+1)+"]:443", "", "login", 5) {
			t.Fatal("allowed attempt refused", i)
		}
	}
	if attemptFrom(s, "[2001:db8:1:2:ffff:ffff:ffff:ffff]:443", "", "login", 5) {
		t.Fatal("address rotation inside one /64 escaped the limit")
	}
	if !attemptFrom(s, "[2001:db8:1:3::1]:443", "", "login", 5) {
		t.Fatal("a neighbouring /64 shared the exhausted budget")
	}
	if got := limiterClient("2001:db8:1:2:aaaa::1"); got != "2001:db8:1:2::/64" {
		t.Fatal("unexpected IPv6 limiter key", got)
	}
	if got := limiterClient("::ffff:192.0.2.7"); got != "::ffff:192.0.2.7" {
		t.Fatal("IPv4-mapped address grouped as IPv6", got)
	}
	if got := limiterClient("not-an-address"); got != "not-an-address" {
		t.Fatal("unparseable address changed", got)
	}
}

// X-Real-IP is trusted only from a configured proxy; anyone else could forge
// a fresh address on every request.
func TestLimiterTrustsForwardedAddressOnlyFromProxies(t *testing.T) {
	direct := limiterServer()
	if !attemptFrom(direct, "192.0.2.20:1000", "198.51.100.1", "login", 1) || attemptFrom(direct, "192.0.2.20:1000", "198.51.100.2", "login", 1) {
		t.Fatal("a direct client escaped the limit with a forged X-Real-IP")
	}
	proxied := limiterServer("127.0.0.1/32", "::1/128")
	if !attemptFrom(proxied, "127.0.0.1:5000", "198.51.100.1", "login", 1) || !attemptFrom(proxied, "[::1]:5000", "198.51.100.2", "login", 1) {
		t.Fatal("distinct readers behind the trusted proxy shared one budget")
	}
	if attemptFrom(proxied, "127.0.0.1:5001", "198.51.100.1", "login", 1) {
		t.Fatal("reader behind the proxy escaped the limit")
	}
	if got := proxied.clientIP(httptest.NewRequest("GET", "/", nil)); got != "192.0.2.1" {
		t.Fatal("client without forwarded address", got)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("X-Real-IP", "not-an-address")
	if got := proxied.clientIP(r); got != "127.0.0.1" {
		t.Fatal("invalid forwarded address accepted", got)
	}
}

// The table is bounded, but filling it must not refuse every new reader: that
// would let anyone with enough addresses lock the whole site out of sign-in and
// comments. The clients idle longest are forgotten instead.
func TestLimiterStaysBoundedWithoutLockingEveryoneOut(t *testing.T) {
	s := limiterServer()
	now := time.Now()
	for i := range limiterClients {
		s.attempts["write:flood-"+strconv.Itoa(i)] = []time.Time{now.Add(-time.Duration(limiterClients-i) * time.Millisecond)}
	}
	s.attempts["write:expired"] = []time.Time{now.Add(-limiterWindow - time.Minute)}
	if !attemptFrom(s, "192.0.2.30:1000", "", "write", 100) {
		t.Fatal("a new reader was refused because the limiter table was full")
	}
	if len(s.attempts) > limiterClients {
		t.Fatal("limiter table grew past its bound", len(s.attempts))
	}
	if _, kept := s.attempts["write:expired"]; kept {
		t.Fatal("expired client kept while active ones were forgotten")
	}
	if _, kept := s.attempts["write:flood-0"]; kept {
		t.Fatal("the longest idle client was kept")
	}
	if _, kept := s.attempts["write:flood-"+strconv.Itoa(limiterClients-1)]; !kept {
		t.Fatal("the most recent client was forgotten")
	}
	// A known client at its limit stays limited even while the table is full.
	s.attempts["write:192.0.2.31"] = []time.Time{now, now}
	if attemptFrom(s, "192.0.2.31:1000", "", "write", 2) {
		t.Fatal("a limited client escaped while the table was full")
	}
}
