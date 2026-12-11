/*

SRVsite -- a tiny, database-free website engine.

Version 0.85 by Jay Brunet jay@pjbrunet.com
SRVsite comes with ABSOLUTELY NO WARRANTY; See GPLv2
https://www.gnu.org/licenses/old-licenses/gpl-2.0.html

PRINCIPLES

	Prefer no database. Instead we use toml & json files.
	Avoid excessive error checking; nothing here is mission critical.
	Avoid routes, just use r.URL.Path.
	Minimize external dependencies.

HOW IT WORKS

	The page chrome lives in head.srv, top.srv, nav.srv and foot.srv.
	The page list, navigation tabs, port, site title and contact address
	live in srvsite.toml. Each [[pages]] block names a body file
	(pick_file). A page may also name an optional page-specific config
	file (config) whose SHAPE tells the engine what KIND of page it is --
	a [[posts]] array makes it a blog (see PAGE-SPECIFIC CONFIG below).

	Identity is carried by a server-side session: a random token in an
	HttpOnly/Secure/SameSite cookie. Sessions persist to sessions.json so
	a restart does not log everyone out. License keys are checked against
	users.json, which is the source of truth (edit it by hand).

	For technical support or managed hosting, visit SRVpress.com

*/

package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
)

//===== WEBSITE

type navOption struct {
	URL      string
	Name     string // navigation menu name
	Active   bool   // highlighting the navigation
	PageHead string // .page-head
	PickFile string // the content for the page
	Config   string // optional page-specific config file (see PAGE-SPECIFIC CONFIG)
}
type navOptionsPage struct {
	SiteTitle  string // main title tag
	BasePath   string // URL prefix when served under a subdirectory
	Title      string // Active title highlighted in nav
	Options    []navOption
	LoggedIn   bool   // true when a valid session cookie is present
	LicenseKey string // the caller's own license key (for a members page)
	// PageBody is the rendered body for the current page. It is passed as
	// DATA (not template source), so page content files (blog posts, etc.)
	// may contain ANY pasted HTML/CSS/JS -- including "{{" -- without being
	// reinterpreted as a template directive.
	PageBody template.HTML
}

func getNavOptions(cfg SiteConfig) navOptionsPage {
	// Pages come straight from srvsite.toml. To add a page (and its nav tab),
	// just add another [[pages]] block -- no code change needed here.
	var newOptions []navOption
	for _, p := range cfg.Pages {
		newOptions = append(newOptions, navOption{
			URL:      cfg.BasePath + p.URL,
			Name:     p.Name,
			Active:   false,
			PageHead: p.PageHead,
			PickFile: p.PickFile,
			Config:   p.Config, // optional page-specific config file
		})
	}

	return navOptionsPage{
		SiteTitle: cfg.SiteTitle,
		BasePath:  cfg.BasePath,
		Title:     "Undefined", // set by drawPage using r.URL.Path
		Options:   newOptions,
	}
} // getNavOptions

// canonicalPath reports whether path should be redirected, and to where.
// Only two shapes are non-canonical: a trailing slash on anything other than
// the root ("/blog/" -> "/blog") and a missing slash on the root when the site
// is mounted under base_path ("/srvtest" -> "/srvtest/"). Everything else,
// including every 404, is left alone.
//
// The target is always a URL the CLIENT can use, so base_path has to be in it
// even when the proxy stripped it before forwarding: a proxy that forwards
// example.com/demo/blog/ as /blog/ would otherwise be answered with a
// Location of /blog, which the browser resolves against the domain root and
// so leaves the mounted site. A path that already carries the prefix (a proxy
// that forwards it untouched) is trimmed as it stands.
func canonicalPath(path, basePath string) (string, bool) {
	root := basePath + "/" // "/" when mounted at the domain root
	if path == root {
		return "", false // already the canonical root
	}
	if path == basePath && basePath != "" {
		return root, true // "/prefix" -> "/prefix/"
	}
	if len(path) > 1 && strings.HasSuffix(path, "/") {
		trimmed := strings.TrimRight(path, "/")
		if trimmed == "" {
			return root, true // "//" is the root, not an empty Location
		}
		// Segment compare, not HasPrefix: "/demo" must not claim "/demolition".
		if basePath != "" && trimmed != basePath && !strings.HasPrefix(trimmed, basePath+"/") {
			trimmed = basePath + trimmed // the proxy stripped the prefix
		}
		if trimmed == basePath {
			return root, true // "/prefix//" is the root too, in one hop
		}
		return trimmed, true // "/blog/" -> "/blog", or "/prefix/blog"
	}
	return "", false
}

// Basic hardening headers. Applied to every HTML page.
func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	// Self-contained: no third-party origins. Every page is assembled from
	// this directory's own files, so inline style/script are the only
	// relaxations needed (page bodies may carry their own CSS/JS).
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
}

func drawPage(w http.ResponseWriter, r *http.Request, cfg SiteConfig) {

	// This function builds HTML pages in realtime by concatenating these strings.
	// Expected: head.srv, top.srv, nav.srv, foot.srv + any files listed in srvsite.toml

	setSecurityHeaders(w)

	// One canonical URL per page: a path with a stray trailing slash is
	// redirected to the exact form (and "/" to the base_path root). Page
	// matching below stays an exact string compare, and a guest's /members
	// still gets a plain 404 rather than a redirect that would advertise it.
	if target, ok := canonicalPath(r.URL.Path, cfg.BasePath); ok {
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}

	// When served under a subdirectory (base_path in srvsite.toml), strip that
	// prefix so page matching and generated links stay correct behind a proxy
	// that forwards the full path.
	// The prefix is matched as a whole path segment: with base_path "/demo",
	// "/demolition" is not this site's "/lition".
	localPath := r.URL.Path
	if cfg.BasePath != "" && (localPath == cfg.BasePath || strings.HasPrefix(localPath, cfg.BasePath+"/")) {
		localPath = strings.TrimPrefix(localPath, cfg.BasePath)
		if localPath == "" {
			localPath = "/"
		}
	}

	head := fileToStr("head.srv")
	top := fileToStr("top.srv")
	nav := fileToStr("nav.srv")
	middleTop := `<div id="middle">`
	// "pick" content goes here, according to srvsite.toml
	middleBottom := `</div><!-- #middle -->`
	foot := fileToStr("foot.srv")
	footjs := fileToStr("foot.js")
	// end HTML structure

	data := getNavOptions(cfg) // cfg is loaded once at startup

	// Identity comes from the session cookie, never from the URL.
	sess, loggedIn := getSession(r)
	data.LoggedIn = loggedIn
	if loggedIn {
		_, data.LicenseKey = GetLicenseKeyBySaleID(sess.SaleID)
		// Refresh the browser cookie on every authenticated pageview so
		// it slides forward and effectively never expires for an active
		// user (the server-side TTL is the real limit).
		if c, err := r.Cookie(sessionCookie); err == nil {
			setSessionCookie(w, r, c.Value)
		}
	}

	var pick string
	is404 := true
	// The template has .Active conditional that highlights nav tab for the page we're on.
	for i := range data.Options {
		if localPath == strings.TrimPrefix(data.Options[i].URL, cfg.BasePath) {
			data.Title = data.Options[i].Name
			data.Options[i].Active = true
			is404 = false
			// The page body may be a plain .srv file, or generated from an
			// optional page-specific config file (a blog, a FAQ, ...).
			pick = renderPageBody(data.Options[i])

			// Pages under a login (e.g. the members /members page) are only
			// served to a valid session. A guest gets a plain 404, so the
			// page's existence is not advertised.
			if localPath == "/members" && !loggedIn {
				is404 = true
			}
		}
	}

	if is404 { // post not found
		// A real 404 (no redirect) so random scanners get nothing useful
		// and don't get bounced onto the homepage.
		fmt.Println("\033[0;31m404\033[0m")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, "<!DOCTYPE html><html><head><title>404 Not Found</title></head><body><h1>404 Not Found</h1></body></html>")
		return
	}

	// gowebexamples.com/templates/ levelup.gitconnected.com/learn-and-use-templates-in-go-aa6146b01a38
	// The page body is injected as DATA ({{.PageBody}}), never spliced into the
	// template source, so pasted HTML/CSS/JS is treated as literal content.
	data.PageBody = template.HTML(pick)

	t, _ := template.New("moo").Parse(head + top + nav + middleTop + `{{.PageBody}}` + middleBottom + foot + footjs)
	t.Execute(w, data)

	fmt.Fprintf(w, "</body></html>")

	// Log to console. Check on this in a tmux session. Ignores 404s.
	//
	// This is the one line a visitor reaches without a login or a form, so both
	// fields are bounded: the path arrives here percent-decoded (a %0a is a real
	// newline by now) and the Referer is whatever the client sent.
	strSum := sumASCII(r.Header.Get("User-Agent") + clientIP(r))
	fmt.Println(strSum + " " + time.Now().Format("3:04pm 1-2-2006") + " " +
		clipLog(r.URL.Path, maxLoggedField) + " " + clipLog(r.Header.Get("Referer"), maxLoggedField))
} // drawPage

//===== MISC

func fileToStr(file string) string { // Why isn't this built into the language?
	tempBytes, _ := os.ReadFile(file)
	return string(tempBytes)
}

func sumASCII(s string) string {
	var sum int
	for _, char := range s {
		sum += int(char)
	}
	return fmt.Sprintf("%d", sum)
}

// Mask a license key for logs, e.g. DEMO0001-****...0001
func maskKey(k string) string {
	if len(k) <= 12 {
		return "****"
	}
	// The head is echoed to the console and login.log, so it must not carry
	// control bytes: eight is enough for ESC[2J ESC[H to clear the pane.
	head := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '_'
		}
		return r
	}, k[:8])
	return head + "-****-" + k[len(k)-4:]
}

// Longest run of caller-supplied text kept in one log line. A real path or a
// real Referer is short; nothing legitimate is near this. The bound exists
// because both values reach the log straight from the request: without it the
// caller picks the size of the line, and a single anonymous GET with a
// 60000-byte Referer was measured writing exactly that many bytes.
const maxLoggedField = 256

// clipLog bounds caller-supplied text for one log line, cutting on a rune
// boundary so a multi-byte character is never left half-written.
func clipLog(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// Write a file atomically (temp file + rename) so a crash or a partial write
// can never leave users.json / leads.json truncated or invalid.
func atomicWriteFile(name string, data []byte) error {
	tmp := name + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

//===== INCOMING FORMS & AJAX

// formCatOf is the part of a form field name after the last underscore:
// "srvsite_contact" -> "contact". A name with no underscore is its own
// category, as it always was.
func formCatOf(k string) string {
	if i := strings.LastIndex(k, "_"); i >= 0 {
		return k[i+1:]
	}
	return k
}

// loginKeys returns the names of the login fields in the body, sorted so that
// nothing the runtime chose can decide what happens. Every one is tried: a cap
// on the count would let a caller choose which candidates are seen, and a real
// key sorted past the cap would be counted as a failure.
func loginKeys(t map[string]string) []string {
	keys := make([]string, 0, 1)
	for k := range t {
		if formCatOf(k) == "login" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// handleForm receives a single-key JSON object from the browser, e.g.
//
//	{"srvsite_contact":"{\"name\":\"...\",\"email\":\"...\",\"message\":\"...\"}"}
//	{"srvsite_login":"DEMO0001-...."}
//
// The part after the last underscore is the "category". Login is handled
// first and separately; add other categories to the loop below.
func handleForm(w http.ResponseWriter, r *http.Request) {

	// GET is the stamp fetch: one round trip, then the POST that spends it.
	if r.Method == http.MethodGet {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, issueNonce())
		return
	}

	type MyData map[string]string

	// No form on this site sends more than a short message, so anything large
	// is junk. This also keeps an unbounded body out of leads.json.
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFormBytes))
	var t MyData
	err := decoder.Decode(&t)
	if err != nil {
		// Too large is the one case worth telling apart from malformed junk.
		status := http.StatusBadRequest
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			status = http.StatusRequestEntityTooLarge
		}
		w.WriteHeader(status)
		fmt.Fprint(w, "fail")
		return
	}

	// Scope is login + form: an address blocked for guessing keys is not
	// allowed to submit the contact form either. One check, before any case.
	ip := clientIP(r)
	if isBlocked(ip) {
		fmt.Println("\033[0;31mblocked\033[0m form post from " + ip)
		w.Write([]byte("fail"))
		return
	}

	// Login is handled once, here, and never inside a map walk: the walk's
	// order is the runtime's to choose, so the response, the failure counter
	// and the blocklist would all depend on which field came first.
	//
	// A body carrying a valid key succeeds, whatever else it carries. Only a
	// body with no valid key can count as a failure: otherwise a stray extra
	// *_login field could block the address of a real customer who sent a
	// correct key.
	if keys := loginKeys(t); len(keys) > 0 {
		candidates := make([]string, len(keys))
		for i, k := range keys {
			candidates[i] = t[k]
		}
		good, saleID, found := verifyLicenseKeys(candidates)

		// One console line per login post, whatever it carried. The line
		// names the key that came closest to being right -- the valid one on
		// success, otherwise the first candidate we looked at -- so a failed
		// login is still identifiable without the body deciding the size of
		// the log. The verdict describes the whole body, not that one key.
		shown, verdict, colour := candidates[0], verdictFor(candidates), "\033[0;31m"
		if found {
			shown, verdict, colour = good, verdictValid, "\033[0;32m"
		}
		fmt.Println(colour + verdict + "\033[0m licenseKey " + maskKey(shown) + " " + strconv.Itoa(len(candidates)) + " candidate(s)")

		if !found {
			if loginFailed(ip) {
				fmt.Println("\033[0;31mblocked\033[0m " + ip + " after " + strconv.Itoa(maxLoginFailures) + " failed logins")
			}
			logCat(sumASCII(r.Header.Get("User-Agent")+ip)+" "+time.Now().Format("15:04:05 1-2-06")+" "+maskKey(shown)+" "+verdict, "login")
			w.Write([]byte("fail"))
			return
		}

		loginSucceeded(ip)
		createSession(w, r, saleID)
		logCat(sumASCII(r.Header.Get("User-Agent")+ip)+" "+time.Now().Format("15:04:05 1-2-06")+" "+maskKey(good)+" valid", "login")
		w.Write([]byte("ok"))
		return
	}

	// Everything else. A form posts exactly one key/value pair, so at most ONE
	// of these fields is the real submission. The count comes from the body, so
	// nothing here may repeat per field: a 64 KB post carrying 783 *_contact
	// fields once wrote 783 leads, 783 log lines and 783 emails.
	//
	// The field is chosen rather than walked, so the runtime's order cannot pick
	// it either: names are sorted and the first contact field wins, and with no
	// contact field the lowest-sorted name is what gets reported.
	//
	// Checksum of user-agent, helpful to follow logs.
	strSum := sumASCII(r.Header.Get("User-Agent") + clientIP(r))
	now := time.Now().Format("15:04:05 1-2-06")

	names := make([]string, 0, len(t))
	for k := range t {
		names = append(names, k)
	}
	sort.Strings(names)

	var contact string
	for _, k := range names {
		if formCatOf(k) == "contact" {
			contact = k
			break
		}
	}
	if contact != "" {
		// A public contact-form submission. The key must be a stamp this
		// process issued (see leadform.go): a body posted straight at /form
		// with no stamp is what the bulk senders do, and it is refused here
		// before anything is stored, mailed or logged.
		v := sanitizeLog(t[contact])
		var sent LeadRecord
		if err := json.Unmarshal([]byte(v), &sent); err != nil {
			// Malformed is not the same as unstamped: keep answering 400, as
			// this endpoint always has, so a broken sender is told apart from
			// a bulk one.
			logCat(strSum+" "+now+" rejected "+clipLog(v, maxLoggedField), "contact")
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte("fail"))
			return
		}
		// The stamp is the part a script will not have. It travels inside the
		// lead rather than as the key, because formCatOf splits the key on the
		// last underscore and a base64url stamp contains one.
		if !checkNonce(sent.Nonce) {
			fmt.Println("\033[0;33mform\033[0m refused a submission without a nonce")
			logCat(strSum+" "+now+" rejected "+clipLog(v, maxLoggedField), "contact")
			w.Write([]byte("fail"))
			return
		}
		// A field left in the markup for a script to fill in. Answer with the
		// success message and store nothing, so the sender learns nothing.
		if strings.TrimSpace(sent.Website) != "" {
			fmt.Println("\033[0;33mform\033[0m honeypot filled, nothing stored")
			w.Write([]byte("ok"))
			return
		}
		// The value is logged whether or not it was stored: when the store
		// refuses a submission this line is the only surviving copy of it.
		if bad, reason := leadRefusal(v); bad != "" {
			logCat(strSum+" "+now+" rejected "+clipLog(v, maxLoggedField), "contact")
			w.Write([]byte("fail:" + bad + ":" + reason))
			return
		}
		if saveLead(v, r) {
			logCat(strSum+" "+now+" "+clipLog(v, maxLoggedField), "contact")
			w.Write([]byte("ok"))
		} else {
			logCat(strSum+" "+now+" rejected "+clipLog(v, maxLoggedField), "contact")
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte("fail"))
			return
		}
	} else if len(names) > 0 {
		// invalid AJAX
		k := names[0]
		fmt.Println("\033[0;33m" + formCatOf(k) + "\033[0m " + strSum + " " + now + " " + clipLog(sanitizeLog(t[k]), maxLoggedField))
	}

} // handleForm

//===== SESSIONS

// Identity is proven once (by the license key) and then carried by an opaque
// server-side session token stored in an HttpOnly cookie. Nothing in the URL,
// and nothing the client can fabricate, grants access.
//
// Sessions are PERSISTED to sessionFile so they survive a restart. The file
// holds the raw session tokens, so it is written 0600 and should be treated
// like a password store. No database, just a JSON file.

const sessionCookie = "srv_session"

// How long an idle session lives. Kept long so a client is not logged out
// mid-project; every authenticated pageview refreshes it (sliding window).
const sessionTTL = 30 * 24 * time.Hour

// The browser cookie is asked to live as long as browsers allow. Chrome caps
// cookie Max-Age at 400 days and silently clamps anything larger, so 400 days
// is the practical maximum. The server keeps its own (shorter) TTL above; the
// cookie is only the envelope, and the token inside it is what really decides
// access. It is re-issued on every authenticated pageview (see drawPage), so
// an active user's cookie never reaches this ceiling.
const cookieMaxAge = 400 * 24 * time.Hour

const sessionFile = "sessions.json"

type Session struct {
	SaleID  string
	Expires time.Time
}

var (
	sessions   = make(map[string]*Session)
	sessionsMu sync.RWMutex

	// Set whenever the session map changes. Sliding-expiration touches are
	// batched: they only set this flag, and flushSessions persists them a few
	// times a minute, so a busy site does not rewrite the file per request.
	sessionsDirty bool
)

func secureCookie(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

// setSessionCookie writes the session cookie. Its Max-Age is deliberately the
// largest value browsers honour (see cookieMaxAge) so the browser keeps it for
// as long as possible.
func setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secureCookie(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(cookieMaxAge.Seconds()),
	})
}

func createSession(w http.ResponseWriter, r *http.Request, saleID string) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		fmt.Println("session: rand error", err)
		return
	}
	token := base64.RawURLEncoding.EncodeToString(b)

	sessionsMu.Lock()
	sessions[token] = &Session{SaleID: saleID, Expires: time.Now().Add(sessionTTL)}
	sessionsDirty = true
	sessionsMu.Unlock()

	// Persist immediately so a restart right after login keeps the user in.
	saveSessions()

	setSessionCookie(w, r, token)
}

func getSession(r *http.Request) (*Session, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, false
	}
	sessionsMu.RLock()
	sess, ok := sessions[c.Value]
	sessionsMu.RUnlock()
	if !ok {
		return nil, false
	}
	if time.Now().After(sess.Expires) {
		destroySession(c.Value)
		return nil, false
	}
	// Sliding expiration: keep an active session alive. The flush of this
	// update is batched (see sessionsDirty / flushSessions), so we only mark
	// the map dirty here rather than writing the file on every request.
	sessionsMu.Lock()
	sess.Expires = time.Now().Add(sessionTTL)
	sessionsDirty = true
	sessionsMu.Unlock()
	return sess, true
}

func destroySession(token string) {
	sessionsMu.Lock()
	delete(sessions, token)
	sessionsDirty = true
	sessionsMu.Unlock()
}

func logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		destroySession(c.Value)
	}
	// Persist the removal right away so a restart cannot resurrect a token
	// the user just signed out of.
	saveSessions()

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secureCookie(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	http.Redirect(w, r, siteCfg.BasePath+"/", http.StatusSeeOther)
}

//===== SESSION PERSISTENCE

// saveSessions writes every live session to sessionFile. Expired entries are
// dropped first so the file does not grow forever. Callers must not hold
// sessionsMu.
func saveSessions() {
	now := time.Now()

	sessionsMu.Lock()
	live := make(map[string]*Session, len(sessions))
	for token, sess := range sessions {
		if now.After(sess.Expires) {
			continue // expired: let it go
		}
		live[token] = &Session{SaleID: sess.SaleID, Expires: sess.Expires}
	}
	sessionsDirty = false
	sessionsMu.Unlock()

	// The in-memory map is the source of truth, but a failed write during
	// startup must never clobber a valid file with an empty snapshot.
	if len(live) == 0 {
		if _, err := os.Stat(sessionFile); err != nil {
			return // nothing on disk either; no need to create an empty file
		}
	}

	data, err := json.MarshalIndent(live, "", "  ")
	if err != nil {
		fmt.Println("session: marshal error", err)
		return
	}

	// Atomic write (temp + rename) so a crash can never truncate the file.
	// 0600: the tokens in here are as good as the login itself.
	tmp := sessionFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		fmt.Println("session: write error", err)
		return
	}
	if err := os.Rename(tmp, sessionFile); err != nil {
		fmt.Println("session: rename error", err)
	}
}

// loadSessions restores sessions from sessionFile at startup. Expired entries
// are skipped. A missing file (first run) is not an error.
func loadSessions() {
	data, err := os.ReadFile(sessionFile)
	if err != nil {
		if !os.IsNotExist(err) {
			fmt.Println("session: read error", err)
		}
		return
	}

	restored := make(map[string]*Session)
	// An empty file is the normal state of a fresh install, not damage: it is
	// what a deployment that has never had a visitor looks like.
	if len(bytes.TrimSpace(data)) == 0 {
		return
	}
	if err := json.Unmarshal(data, &restored); err != nil {
		fmt.Println("session: parse error (starting with no sessions)", err)
		return
	}

	now := time.Now()
	n := 0
	sessionsMu.Lock()
	for token, sess := range restored {
		if sess == nil || token == "" || now.After(sess.Expires) {
			continue // malformed or expired: drop it
		}
		sessions[token] = &Session{SaleID: sess.SaleID, Expires: sess.Expires}
		n++
	}
	sessionsMu.Unlock()

	if n > 0 {
		fmt.Printf("Restored %d session(s) from %s\n", n, sessionFile)
	}

	// If anything was dropped (expired/malformed), rewrite the file now so it
	// is pruned at startup rather than carrying dead tokens around. This also
	// self-heals a file that somehow lost its permissions.
	if n != len(restored) {
		saveSessions()
	}
}

// flushSessions periodically writes pending changes (sliding-expiration
// updates) so they survive a restart even if the user only browsed around.
// It runs for the life of the process.
func flushSessions() {
	for {
		time.Sleep(time.Minute)
		sessionsMu.RLock()
		dirty := sessionsDirty
		sessionsMu.RUnlock()
		if dirty {
			saveSessions()
		}
	}
}

//===== LOGS

// Strip control bytes from an incoming AJAX value. ESC from a body value reaches a tmux pane, where it can
// clear the screen and paint text over the log the operator is reading. Length
// is NOT bounded here, because this same value is parsed and stored in
// leads.json; cutting it would truncate a real message mid-JSON.
func sanitizeLog(input string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, input)
}

// Security warning, the code calling this is responsible for ensuring (category).log is safe.
func logCat(update string, category string) {
	// Open file in append mode, create if doesn't exist
	file, err := os.OpenFile(category+".log", os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0644)
	defer file.Close() // Ensure the file is closed after this function ends
	if err != nil {
		fmt.Println(err)
		return
	}
	writer := bufio.NewWriter(file)
	_, err = writer.WriteString(update + "\n")

	if err != nil {
		fmt.Println(err)
	}
	writer.Flush()
}

//===== USERS & LOGIN

// The site config, kept package-level so lead handling can reach leads_email
// and site_title without threading cfg through every call. Set once in main().
var siteCfg SiteConfig

// This code is used to lookup, check and retrieve license_key and sale_id.
// users.json is the source of truth and is edited by hand (see README.md).
type LicenseRecord struct {
	SaleID     string `json:"sale_id"`
	LicenseKey string `json:"license_key"`
	Comment    string `json:"comment"`
}

func LoadLicenseRecords() ([]LicenseRecord, error) {
	users, err := os.Open("users.json")
	if err != nil {
		return nil, err
	}
	defer users.Close()

	var recs []LicenseRecord
	dec := json.NewDecoder(users)
	if err := dec.Decode(&recs); err != nil {
		return nil, err
	}
	return recs, nil
}

func GetLicenseKeyBySaleID(target string) (bool, string) {
	recs, _ := LoadLicenseRecords()
	for _, rec := range recs {
		if rec.SaleID == target {
			return true, rec.LicenseKey
		}
	}
	return false, ""
}

// A license key is not ours to format: this engine mints none, and a key may
// come from SRVpress or from a Gumroad sale, which are not all 35 characters.
// These are sanity bounds on a key-shaped string; the lookup is the real check.
const (
	minLicenseKeyLen = 6
	maxLicenseKeyLen = 128
)

// A key that could be in users.json, and so could be a lookup miss rather than
// a malformed string. The two failures mean different things to whoever reads
// the log: a short key is a typo, a key-shaped miss is a guess.
func keyShaped(k string) bool {
	return len(k) >= minLicenseKeyLen && len(k) <= maxLicenseKeyLen
}

// The words a login post is reported with. They describe the BODY, not one
// key, because one line has to speak for every candidate it carried: a body
// that carried a key-shaped miss was guessing, whatever else it also carried,
// so that outranks a shape failure. Chosen here, once, rather than by whichever
// branch happens to run first -- the first candidate is only sorted-first,
// which is not a reason to call a guessing post a typo.
const (
	verdictValid   = "valid"
	verdictInvalid = "invalid"
	verdictBad     = "bad"
)

func verdictFor(candidates []string) string {
	for _, k := range candidates {
		if keyShaped(k) {
			return verdictInvalid
		}
	}
	return verdictBad
}

// verifyLicenseKeys checks every candidate against ONE read of users.json and
// returns the first match in the order given, so a caller that passes its
// candidates in a defined order gets a defined answer. The obvious
// alternative -- a lookup per candidate -- is one read per candidate, and the
// caller's body decides how many candidates there are.
//
// It prints nothing. The count of candidates comes from the request body, so
// any line printed per candidate is a line the caller chose to write: the
// caller logs one line for the whole post instead, whether it carried one
// field or thirty thousand.
func verifyLicenseKeys(candidates []string) (string, string, bool) {
	recs, err := LoadLicenseRecords()
	if err != nil {
		fmt.Println("users.json: " + err.Error())
		return "", "", false
	}
	// First record wins for a duplicate key. The map is built to answer
	// "is this key known", not "which record is this" -- and the record an
	// earlier linear scan would have found is the first one in the file.
	// A hand-edited users.json can repeat a key, so the two must agree.
	byKey := make(map[string]string, len(recs))
	for _, rec := range recs {
		if _, seen := byKey[rec.LicenseKey]; !seen {
			byKey[rec.LicenseKey] = rec.SaleID
		}
	}
	for _, k := range candidates {
		if !keyShaped(k) {
			continue // never worth a lookup
		}
		if saleID, ok := byKey[k]; ok {
			return k, saleID, true
		}
	}
	return "", "", false
}

//===== CONTACT FORM (leads)

// Mail budget, shared by every lead the site sends. Deliberately NOT per
// address: a lead is saved on every post, but mail leaves the machine, and the
// owner's inbox is the limit being defended. A per-address budget would be
// walked straight past by a distributed sender.
const maxLeadMailsPerHour = 30

// A contact form is a short message, not a file transfer. These only cap what
// one submission may occupy in leads.json; honest submissions are far below.
const (
	maxLeadNameLen    = 200
	maxLeadEmailLen   = 320
	maxLeadPhoneLen   = 60
	maxLeadMessageLen = 8192
)

var (
	// Serialises the read-modify-write of leads.json, so concurrent visitors
	// cannot lose each other's records.
	leadsMu sync.Mutex

	leadMailMu     sync.Mutex
	leadMailWindow time.Time
	leadMailSent   int
)

// A generic contact-form submission. The browser posts one JSON object:
//
//	{"name":"...","email":"...","message":"..."}
//
// which is appended to leads.json and, if leads_email is set in
// srvsite.toml, emailed to that address.
type LeadRecord struct {
	Name    string `json:"name"`
	Email   string `json:"email"`
	Phone   string `json:"phone"`
	Message string `json:"message"`
	// Website is the honeypot: a person never sees the field, so anything in
	// it came from a script. Nonce is the stamp the page handed out. Neither is
	// ever stored.
	Website string `json:"website"`
	Nonce   string `json:"nonce"`
	When    string `json:"when"`
}

// leadRefusal applies leadChecks to a submission that arrived as JSON text and
// returns the failing field and the sentence to show, or "" when it passes. It
// is separate from saveLead so that a refusal can be explained rather than
// answered with a bare "fail".
func leadRefusal(v string) (field, says string) {
	var l LeadRecord
	if err := json.Unmarshal([]byte(v), &l); err != nil {
		return "", ""
	}
	if c := firstBad(l); c != nil {
		return c.field, c.says
	}
	return "", ""
}

// saveLead reports whether the submission reached leads.json. A submission
// whose JSON cannot be parsed is refused rather than stored as an empty
// record, and leads.json is only rewritten when it was read successfully.
func saveLead(v string, r *http.Request) bool {
	var newLead LeadRecord
	if err := json.Unmarshal([]byte(v), &newLead); err != nil {
		fmt.Println("\033[0;31mlead rejected\033[0m unparseable submission: " + err.Error())
		return false
	}
	// Bound the stored fields after parsing, never before: cutting the JSON
	// string first would leave invalid JSON and lose the whole submission.
	newLead.Name = clipLog(newLead.Name, maxLeadNameLen)
	newLead.Email = clipLog(newLead.Email, maxLeadEmailLen)
	newLead.Phone = clipLog(newLead.Phone, maxLeadPhoneLen)
	newLead.Message = clipLog(newLead.Message, maxLeadMessageLen)
	newLead.When = time.Now().Format("2006-01-02 15:04:05")
	// Neither of these is part of an enquiry: the stamp is a session secret
	// and the honeypot is empty on every real submission. Never write them out.
	newLead.Nonce = ""
	newLead.Website = ""

	if !appendLead(newLead) {
		return false
	}

	// Email the address configured in srvsite.toml (leads_email) so the owner
	// is told when someone completes the form. Best-effort only: the lead is
	// saved by now, and a mail problem must not turn into a failed submission.
	sendLeadEmail(newLead, r)
	return true
}

// appendLead appends one record to leads.json. The whole read-modify-write is
// serialised: two visitors posting at the same moment otherwise both read the
// same file and the slower write drops the other's record -- measured on this
// shape, 16 concurrent honest posts left 3, 3 and 6 rows over three runs, each
// answered "ok".
// An unreadable file is never overwritten, because appending to the empty
// slice a failed parse leaves behind would drop every earlier enquiry.
func appendLead(lead LeadRecord) bool {
	leadsMu.Lock()
	defer leadsMu.Unlock()

	var leads []LeadRecord
	content, err := os.ReadFile("leads.json")
	switch {
	case err == nil:
		if err := json.Unmarshal(content, &leads); err != nil {
			fmt.Println("\033[0;31mlead not saved\033[0m leads.json unreadable: " + err.Error())
			return false
		}
	case !os.IsNotExist(err):
		fmt.Println("\033[0;31mlead not saved\033[0m leads.json: " + err.Error())
		return false
	}

	leads = append(leads, lead)
	formatted, err := json.MarshalIndent(leads, "", "  ")
	if err != nil {
		fmt.Println("\033[0;31mlead not saved\033[0m " + err.Error())
		return false
	}
	if err := atomicWriteFile("leads.json", formatted); err != nil {
		fmt.Println("\033[0;31mlead not saved\033[0m " + err.Error())
		return false
	}
	return true
}

// sendLeadEmail notifies the address configured in srvsite.toml (leads_email)
// that a new contact form submission arrived. Mail is handed to the local
// MTA, so plain "mail -s" is enough. This is best-effort: a delivery problem
// must never break the form, so errors are only logged, never returned.
func sendLeadEmail(lead LeadRecord, r *http.Request) {
	if siteCfg.LeadsEmail == "" {
		return // notifications not configured
	}

	// Client IP, from the same helper the login blocklist uses. x-real-ip is
	// not it: a proxy may pass a client-supplied value through untouched.
	ip := clientIP(r)

	var b strings.Builder
	b.WriteString("New contact form submission\n\n")
	fmt.Fprintf(&b, "Name:    %s\n", lead.Name)
	fmt.Fprintf(&b, "Email:   %s\n", lead.Email)
	fmt.Fprintf(&b, "Message: %s\n", lead.Message)
	b.WriteString("\n--- server ---\n")
	fmt.Fprintf(&b, "When: %s\n", time.Now().Format("2006-01-02 15:04:05 MST"))
	fmt.Fprintf(&b, "IP:   %s\n", ip)
	if host, err := os.Hostname(); err == nil {
		fmt.Fprintf(&b, "Host: %s\n", host)
	}
	fmt.Fprintf(&b, "Site: %s\n", siteCfg.SiteTitle)

	subject := "New message on " + siteCfg.SiteTitle

	// One post buys one saved lead and, at most, one mail. The saved lead is
	// the record; the mail is a notification, so dropping it once the budget is
	// spent costs nothing the owner cannot read from leads.json.
	leadMailMu.Lock()
	now := time.Now()
	if leadMailWindow.IsZero() || now.Sub(leadMailWindow) >= time.Hour {
		leadMailWindow, leadMailSent = now, 0
	}
	if leadMailSent >= maxLeadMailsPerHour {
		leadMailMu.Unlock()
		fmt.Println("\033[0;33mlead mail skipped\033[0m hourly budget of " + strconv.Itoa(maxLeadMailsPerHour) + " reached")
		return
	}
	leadMailSent++
	leadMailMu.Unlock()

	cmd := exec.Command("mail", "-s", subject, siteCfg.LeadsEmail)
	cmd.Stdin = strings.NewReader(b.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Println("\033[0;31mlead mail failed:\033[0m " + err.Error() + " " + strings.TrimSpace(string(out)))
		return
	}
	fmt.Println("lead mail sent to " + siteCfg.LeadsEmail)
}

//===== CONFIG (TOML)

// SiteConfig mirrors srvsite.toml. Add a new [[pages]] block there to add a
// page + navigation tab; the Go side needs no changes.
type PageConfig struct {
	URL      string `toml:"url"`
	Name     string `toml:"name"`
	PageHead string `toml:"page_head"`
	PickFile string `toml:"pick_file"`
	// Config is OPTIONAL. When set, it names a page-specific TOML file whose
	// shape (e.g. a [[posts]] array) tells srvsite.go what KIND of page this
	// is. A page without a Config renders exactly like before.
	Config string `toml:"config"`
}

type SiteConfig struct {
	Port       int          `toml:"port"`
	SiteTitle  string       `toml:"site_title"`
	LeadsEmail string       `toml:"leads_email"` // where contact-form notifications are sent
	BasePath   string       `toml:"base_path"`   // optional URL prefix when served under a subdirectory
	Pages      []PageConfig `toml:"pages"`
}

func loadConfig(filename string) SiteConfig {
	// 8080 is only a fallback; set "port" in srvsite.toml for a real deployment.
	cfg := SiteConfig{Port: 8080}
	if _, err := toml.DecodeFile(filename, &cfg); err != nil {
		fmt.Println("\033[0;31mconfig error:\033[0m " + err.Error())
	}
	return cfg
}

//===== PAGE-SPECIFIC CONFIG

// A page may name an optional page-specific config file in srvsite.toml (the
// "config" key of a [[pages]] block). The SHAPE of that file tells srvsite.go
// what KIND of page this is, so it can be rendered differently than a plain
// .srv body. Detection is by structure, not filename, so the file can be named
// anything. To add a new kind of page later (e.g. a FAQ with a faq.toml), add
// a Kind constant, teach detectPageKind() its signature key, and add a case to
// renderPageBody().

type PageKind string

const (
	KindPlain PageKind = ""     // no page config, or an unrecognised one
	KindBlog  PageKind = "blog" // a page config containing a [[posts]] array
)

// pageMeta is the decoded-once view of a page-specific TOML file.
type pageMeta struct {
	Kind PageKind
	File string
	Data []byte
	Raw  map[string]interface{}
}

// detectPageKind inspects which known array-of-tables keys a page config
// defines. A [[posts]] array marks a blog; future kinds hang off their own
// signature arrays.
func detectPageKind(raw map[string]interface{}) PageKind {
	if _, ok := raw["posts"].([]map[string]interface{}); ok {
		return KindBlog
	}
	return KindPlain
}

func loadPageMeta(path string) *pageMeta {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("\033[0;31mpage config error:\033[0m " + path + ": " + err.Error())
		return nil
	}
	var raw map[string]interface{}
	if _, err := toml.Decode(string(data), &raw); err != nil {
		fmt.Println("\033[0;31mpage config error:\033[0m " + path + ": " + err.Error())
		return nil
	}
	if len(raw) == 0 {
		fmt.Println("\033[0;31mpage config error:\033[0m " + path + ": empty")
		return nil
	}
	return &pageMeta{Kind: detectPageKind(raw), File: path, Data: data, Raw: raw}
}

// renderPageBody produces the body for a page. Pages with no config, or with a
// config we don't recognise yet, render their pick_file (.srv) unchanged, so
// adding this feature can never break an existing plain page.
func renderPageBody(opt navOption) string {
	pick := fileToStr(opt.PickFile)
	if opt.Config == "" {
		return pick
	}
	meta := loadPageMeta(opt.Config)
	if meta == nil {
		return pick // config unreadable -> fall back to the plain .srv body
	}
	switch meta.Kind {
	case KindBlog:
		// The .srv shell (here: just the page CSS) plus the generated blog.
		return pick + drawBlogBody(meta)
	default:
		return pick
	}
}

//===== BLOG PAGES

// BlogConfig is the typed shape of a blog page config file (blog.toml). Post
// bodies live in separate files so the TOML stays small; those files may hold
// any HTML/CSS/JS (not markdown).
type BlogPost struct {
	ID      string `toml:"id"`    // slug, used in the URL hash (#id)
	Title   string `toml:"title"` // headline
	Date    string `toml:"date"`  // free text, e.g. "March 4, 2026"
	Author  string `toml:"author"`
	Image   string `toml:"image"`   // optional 1200x800 hero image
	Audio   string `toml:"audio"`   // optional MP3 narration
	Excerpt string `toml:"excerpt"` // 1-2 sentences for the preview card
	File    string `toml:"file"`    // content file, relative to content_dir
}

type BlogConfig struct {
	ContentDir string     `toml:"content_dir"` // dir prepended to each post File
	Intro      string     `toml:"intro"`       // HTML shown above the reader
	AuthorBio  string     `toml:"author_bio"`  // HTML shown under every post
	Posts      []BlogPost `toml:"posts"`
}

// esc3 escapes the same three characters the original blog JS escaped
// (& < >), in the same order, so the rendered page looks identical.
func esc3(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	return strings.ReplaceAll(s, ">", "&gt;")
}

// blogGradient reproduces (bit-for-bit) the client-side gradientFor() the blog
// used when a post had no image, so image-less posts look the same as before.
func blogGradient(title string) string {
	hash := 0
	for _, ch := range title {
		hash = (hash*31 + int(ch)) % 100000
	}
	hue := hash % 360
	hue2 := (hue + 45) % 360
	return fmt.Sprintf("linear-gradient(135deg, hsl(%d,45%%,28%%), hsl(%d,55%%,15%%))", hue, hue2)
}

func blogBg(image, title string) string {
	if image != "" {
		return "background-image:url('" + image + "');"
	}
	return "background-image:" + blogGradient(title) + ";"
}

// drawBlogPost renders one post exactly like the old client-side showPost().
func drawBlogPost(p BlogPost, bio, body string) string {
	audio := ""
	if p.Audio != "" {
		audio = `<audio id="post-audio" src="` + p.Audio + `" preload="none"></audio>` +
			`<button class="audio-btn" id="audio-toggle" type="button" aria-label="Play audio narration">[&#9654;] Blog Audio</button>`
	}
	return `<div id="post-hero" style="` + blogBg(p.Image, p.Title) + `">` +
		`<div class="hero-inner"><h1>` + esc3(p.Title) + `</h1></div>` +
		`</div>` +
		`<div id="post-byline">` +
		`<div class="byline-meta">By ` + esc3(p.Author) + ` &nbsp;&middot;&nbsp; ` + esc3(p.Date) + `</div>` +
		audio +
		`</div>` +
		`<div id="post-content">` + body +
		`<div id="post-author">` + bio + `</div>` +
		`</div>`
}

// drawBlogCard renders one preview card exactly like the old renderPreviews().
func drawBlogCard(i int, p BlogPost) string {
	return `<div class="post-card" data-index="` + strconv.Itoa(i) + `" id="card-` + p.ID + `">` +
		`<div class="thumb" style="` + blogBg(p.Image, p.Title) + `">` +
		`<div class="thumb-title">` + esc3(p.Title) + `</div>` +
		`</div>` +
		`<div class="card-body">` +
		`<div class="card-date">` + esc3(p.Date) + `</div>` +
		`<div class="card-excerpt">` + esc3(p.Excerpt) + `</div>` +
		`<div class="card-action">More &rarr;</div>` +
		`</div>` +
		`</div>`
}

// drawBlogBody generates the whole blog body (container, intro, reader, cards
// and a small runtime script) from the page's config file. The post markup and
// card markup are built server-side; the script only swaps the reader and
// moves the "active" highlight.
func drawBlogBody(meta *pageMeta) string {
	var bc BlogConfig
	if _, err := toml.Decode(string(meta.Data), &bc); err != nil {
		fmt.Println("\033[0;31mblog config error:\033[0m " + meta.File + ": " + err.Error())
		return ""
	}

	type jsPost struct {
		ID   string `json:"id"`
		HTML string `json:"html"`
	}
	frags := make([]jsPost, 0, len(bc.Posts))
	var cards strings.Builder
	for i, p := range bc.Posts {
		body := fileToStr(filepath.Join(bc.ContentDir, p.File))
		frags = append(frags, jsPost{ID: p.ID, HTML: drawBlogPost(p, bc.AuthorBio, body)})
		cards.WriteString("\n\t\t\t" + drawBlogCard(i, p))
	}

	// The first post shows by default (same as the old JS behaviour).
	first := ""
	if len(frags) > 0 {
		first = frags[0].HTML
	}

	// json.Marshal escapes < > & so the payload is safe inside <script>.
	payload, _ := json.Marshal(map[string]interface{}{"posts": frags})

	var b strings.Builder
	b.WriteString(`<div id="content-lower">`)
	b.WriteString("\n\t<div id=\"blog-intro\">" + bc.Intro + "</div>")
	b.WriteString("\n\t<div id=\"post-reader\">" + first + "</div>")
	b.WriteString("\n\t<div id=\"post-grid-section\">\n\t\t<div id=\"post-grid\">" + cards.String() + "\n\t\t</div>\n\t</div>\n")
	b.WriteString("</div>\n")
	b.WriteString(blogRuntimeJS(payload))
	return b.String()
}

// blogRuntimeJS emits the minimal client-side glue: the server already built
// every post fragment, so this only swaps the reader, wires the audio button,
// and keeps the preview-card highlight in sync (plus #hash deep links).
func blogRuntimeJS(payload []byte) string {
	return `<script>
/* The blog design and data are generated server-side in srvsite.go from this
   page's config file (blog.toml). This script only swaps the reader and keeps
   the preview-card highlight in sync with the URL hash. */
var SRV_BLOG = ` + string(payload) + `;
function srvShowPost(i, scroll) {
	var p = SRV_BLOG.posts[i]; if (!p) return;
	var reader = document.getElementById("post-reader"); if (!reader) return;
	reader.innerHTML = p.html;
	var a = document.getElementById("audio-toggle");
	if (a) {
		var el = document.getElementById("post-audio");
		a.onclick = function () { if (!el) return; if (el.paused) el.play(); else el.pause(); };
		el.onplay = function () { a.innerHTML = "[&#10073;&#10073;] Pause Audio"; };
		el.onpause = function () { a.innerHTML = "[&#9654;] Blog Audio"; };
		el.onended = function () { a.innerHTML = "[&#9654;] Blog Audio"; };
	}
	var cards = document.getElementsByClassName("post-card");
	for (var c = 0; c < cards.length; c++) {
		var act = cards[c].querySelector(".card-action");
		if (parseInt(cards[c].getAttribute("data-index"), 10) === i) {
			cards[c].className = "post-card active";
			cards[c].style.display = "none";
			if (act) act.innerHTML = "Currently Reading &bull;";
		} else {
			cards[c].className = "post-card";
			cards[c].style.display = "";
			if (act) act.innerHTML = "More &rarr;";
		}
	}
	if (scroll) {
		reader.scrollIntoView({ behavior: "smooth", block: "start" });
		if (history.pushState) history.pushState(null, null, "#" + p.id);
		else window.location.hash = p.id;
	}
}
function srvInitBlog() {
	var cards = document.getElementsByClassName("post-card");
	for (var c = 0; c < cards.length; c++) {
		cards[c].onclick = function () {
			srvShowPost(parseInt(this.getAttribute("data-index"), 10), true);
		};
	}
	var start = 0, h = window.location.hash.replace("#", "");
	if (h) {
		for (var i = 0; i < SRV_BLOG.posts.length; i++) {
			if (SRV_BLOG.posts[i].id === h) { start = i; break; }
		}
	}
	srvShowPost(start, false);
	window.addEventListener("hashchange", function () {
		var cur = window.location.hash.replace("#", "");
		if (cur) {
			for (var i = 0; i < SRV_BLOG.posts.length; i++) {
				if (SRV_BLOG.posts[i].id === cur) { srvShowPost(i, true); break; }
			}
		}
	});
}
if (document.readyState === "loading") {
	document.addEventListener("DOMContentLoaded", srvInitBlog);
} else {
	srvInitBlog();
}
</script>
`
}

//===== END OF PAGE-SPECIFIC CONFIG

//===== MAIN

func main() {

	fmt.Println("---------------------------------")
	fmt.Println(" Starting SRVsite version 0.87")
	fmt.Println("---------------------------------")

	// Config only loaded once, not per pageview.
	// If you change srvsite.toml, restart the app (or let entr do it).
	cfg := loadConfig("srvsite.toml")
	siteCfg = cfg

	// Restore sessions saved by the previous run so a restart does not log
	// everybody out, then keep them flushed in the background.
	loadSessions()
	go flushSessions()

	// Addresses blocked for repeated failed logins, read once here so a
	// blocked request costs a map lookup rather than a file read.
	loadBlockedIPs()

	// This dir contains images, style.css, javascript, etc.
	http.Handle("/assets/", http.StripPrefix("/assets/", http.FileServer(http.Dir("assets"))))
	// When served under a subdirectory (base_path), also expose assets at the
	// prefixed path so absolute asset URLs resolve through the proxy.
	if cfg.BasePath != "" {
		http.Handle(cfg.BasePath+"/assets/", http.StripPrefix(cfg.BasePath+"/assets/", http.FileServer(http.Dir("assets"))))
	}
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		drawPage(w, r, cfg)
	})
	http.HandleFunc("/form", handleForm) // AJAX requests we send from forms.
	http.HandleFunc("/logout", logout)
	// Also serve the AJAX endpoints under the base path, since relative URLs
	// on a page served from a subdirectory resolve to that prefix.
	if cfg.BasePath != "" {
		http.HandleFunc(cfg.BasePath+"/form", handleForm)
		http.HandleFunc(cfg.BasePath+"/logout", logout)
	}

	// Sleep to avoid error "bind: address already in use" -- sleeps once, not per pageview.
	time.Sleep(time.Millisecond * 100)

	// TLS is terminated by the reverse proxy (Caddy), which obtains and renews
	// certificates automatically. This app only ever speaks plain HTTP behind it.
	port := strconv.Itoa(cfg.Port)
	fmt.Println("Listening on port " + port)
	log.Fatal(http.ListenAndServe("127.0.0.1:"+port, nil))
}
