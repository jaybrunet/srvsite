package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// Failures allowed from one address before it is blocked for good.
	maxLoginFailures = 3

	// Largest body any form on this site may send. The contact form carries a
	// short message; nothing legitimate is close to this.
	maxFormBytes = 64 << 10

	// Addresses with a counter kept in memory. Counters are only useful for
	// an address that has not yet reached three, and those are cheap, but a
	// botnet could still grow the map. Past this size, the oldest go.
	maxTrackedAddr = 10000

	// Longest value still an address. IPv6 in its longest form is 45 bytes, so
	// anything longer came from a forwarding header the client wrote. It would
	// otherwise be stored whole in blocked_ips.txt and used whole as a map key.
	maxAddressLen = 45
)

// The human-editable blocklist, next to the other state files (users.json,
// sessions.json). One address per line; a trailing note is kept but ignored.
const blockedIpFile = "blocked_ips.txt"

const blockedIpHeader = `# Blocked addresses -- one per line. Read at startup.
#
# This server blocks an address permanently after three failed logins. To let
# someone back in, delete their line below and restart the server. Lines that
# start with '#' are comments and are never read. Anything after an address on
# the same line is a note kept for you.
#
# Examples of what you are deleting:
#   203.0.113.7   2026-11-29 00:51:12  3 failed logins
#

`

type ipAttempt struct {
	count int
	first time.Time
}

var (
	ipBlockMu   sync.RWMutex
	ipBlocked   = map[string]struct{}{}
	ipAttempts  = map[string]*ipAttempt{}
	ipBlockFile bool // a write already failed; do not hammer the disk
)

// clientIP returns the address to hold responsible for a request.
//
// Behind a reverse proxy RemoteAddr is the proxy, and every visitor looks like
// 127.0.0.1, so a forwarding header is consulted first.
//
// X-Forwarded-For, LAST entry. A reverse proxy (Caddy does this) overwrites or
// appends to this header, so the last entry is what the nearest proxy saw --
// the only value a client cannot forge. Earlier entries are whatever the
// client chose to send.
//
// X-Real-Ip is deliberately NOT used. Not every proxy sets it, and Caddy, unless
// its config says otherwise, does not: it passes a client-supplied value
// straight through. Trusting it lets a client choose the address it is blocked
// by, so it could dodge a block by rotating a header.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.LastIndexByte(xff, ','); i >= 0 {
			xff = xff[i+1:]
		}
		if ip := strings.TrimSpace(xff); ip != "" {
			// Nothing in front of this server is guaranteed to rewrite the
			// header, so this value may be the client's own, and it is what
			// keys the failure counter and what blocked_ips.txt records.
			if len(ip) > maxAddressLen {
				ip = ip[:maxAddressLen]
			}
			return ip
		}
	}
	if ip, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return ip
	}
	return r.RemoteAddr
}

// loadBlockedIPs reads blockedIpFile into the in-memory set. Called once at
// startup. A missing file is normal (nothing blocked yet) and is not an error.
func loadBlockedIPs() {
	data, err := os.ReadFile(blockedIpFile)
	if err != nil {
		if !os.IsNotExist(err) {
			fmt.Println("\033[0;31mblocklist:\033[0m " + err.Error())
		}
		return
	}

	ipBlockMu.Lock()
	defer ipBlockMu.Unlock()
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if i := strings.IndexAny(line, " \t"); i >= 0 {
			line = line[:i] // drop the trailing note
		}
		ipBlocked[line] = struct{}{}
		n++
	}
	if n > 0 {
		fmt.Printf("Restored %d blocked address(es) from %s\n", n, blockedIpFile)
	}
}

// isBlocked reports whether this address is on the list. One map lookup.
func isBlocked(ip string) bool {
	ipBlockMu.RLock()
	_, ok := ipBlocked[ip]
	ipBlockMu.RUnlock()
	return ok
}

// blockIP adds an address to the file and to memory. Appending, never
// rewriting, so a failed write cannot lose the existing list and a hand-edited
// file keeps whatever notes it had.
func blockIP(ip, why string) {
	ipBlockMu.Lock()
	if _, ok := ipBlocked[ip]; ok {
		ipBlockMu.Unlock()
		return
	}
	ipBlocked[ip] = struct{}{}
	delete(ipAttempts, ip)
	failed := ipBlockFile
	ipBlockMu.Unlock()

	if failed {
		return
	}

	f, err := os.OpenFile(blockedIpFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		ipBlockMu.Lock()
		ipBlockFile = true
		ipBlockMu.Unlock()
		fmt.Println("\033[0;31mblocklist:\033[0m " + err.Error())
		return
	}
	// A brand-new file gets the instructions at the top, so the file explains
	// itself to whoever opens it.
	if st, err := f.Stat(); err == nil && st.Size() == 0 {
		f.WriteString(blockedIpHeader)
	}
	fmt.Fprintf(f, "%s  %s  %s\n", ip, time.Now().Format("2006-01-02 15:04:05"), why)
	if err := f.Close(); err != nil {
		ipBlockMu.Lock()
		ipBlockFile = true
		ipBlockMu.Unlock()
		fmt.Println("\033[0;31mblocklist:\033[0m " + err.Error())
	}
}

// loginFailed counts one failure for this address and blocks it on the third.
// Returns true when this call was the one that blocked it.
func loginFailed(ip string) bool {
	ipBlockMu.Lock()
	a := ipAttempts[ip]
	if a == nil {
		a = &ipAttempt{first: time.Now()}
		ipAttempts[ip] = a
	}
	a.count++
	count := a.count
	over := len(ipAttempts) > maxTrackedAddr
	ipBlockMu.Unlock()

	if over {
		pruneAttempts()
	}
	if count >= maxLoginFailures {
		blockIP(ip, fmt.Sprintf("%d failed logins", count))
		return true
	}
	return false
}

// loginSucceeded clears the counter: someone who mistyped twice and then got it
// right is not a guesser.
func loginSucceeded(ip string) {
	ipBlockMu.Lock()
	delete(ipAttempts, ip)
	ipBlockMu.Unlock()
}

// pruneAttempts keeps the counter map bounded. A counter that has not reached
// the limit is only useful for a while, so entries older than an hour go first;
// if every entry is recent (a distributed burst) the oldest half is dropped,
// which loses only progress towards a block, never a block itself.
func pruneAttempts() {
	ipBlockMu.Lock()
	defer ipBlockMu.Unlock()
	if len(ipAttempts) <= maxTrackedAddr {
		return
	}

	cut := time.Now().Add(-time.Hour)
	drop := 0
	for _, a := range ipAttempts {
		if a.first.Before(cut) {
			drop++
		}
	}
	if drop == 0 {
		ips := make([]string, 0, len(ipAttempts))
		for ip := range ipAttempts {
			ips = append(ips, ip)
		}
		sort.Slice(ips, func(i, j int) bool {
			return ipAttempts[ips[i]].first.Before(ipAttempts[ips[j]].first)
		})
		for _, ip := range ips[:len(ips)/2] {
			delete(ipAttempts, ip)
		}
		return
	}
	for ip, a := range ipAttempts {
		if a.first.Before(cut) {
			delete(ipAttempts, ip)
		}
	}
}

// blockedIPList returns the current list, sorted, for display.
func blockedIPList() []string {
	ipBlockMu.RLock()
	defer ipBlockMu.RUnlock()
	out := make([]string, 0, len(ipBlocked))
	for ip := range ipBlocked {
		out = append(out, ip)
	}
	sort.Strings(out)
	return out
}
