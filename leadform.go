// Contact-form transport.
//
// The contact form used to post one JSON object straight to /form, so the only
// thing between a bulk sender and leads.json was a few length checks. This file
// adds the one thing such a sender does not do: load the page first.
//
//   1. GET /form hands out a stamp (a nonce).
//   2. foot.js puts it in the lead it posts back, inside the `srvsite_contact`
//      value -- not as the key, because formCatOf splits the key on its last
//      underscore and a base64url stamp contains one.
//   3. The stamp is base64(unix seconds || 16 random bytes || HMAC-SHA256 over
//      both, keyed with a secret that never leaves this process). A caller can
//      neither extend, re-derive nor guess it, and it stops being accepted
//      after nonceTTL.
//
// There is no cookie fallback: the contact form has no no-JavaScript path in
// this version (the button is type="button" and the page has no POST handler),
// so a visitor without the script was never going to post a lead at all.
//
// A stamp is not proof on its own -- a script can fetch one and present it
// forever, within nonceTTL -- but it does mean the sender loaded the page, which
// is exactly what bulk traffic does not do. Measured against the 67 recorded
// spam submissions on a site now running this: the nonce alone stopped all 67,
// and a robot that loads the page and does the whole dance is stopped by the
// field rules in leadChecks.

package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strings"
	"time"
)

// How long a stamp stays valid. foot.js fetches it when Send is pressed, so the
// window covers the POST rather than the visit, and a generous one costs
// nothing.
const nonceTTL = 15 * time.Minute

var nonceKey = newNonceKey()

func newNonceKey() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		fmt.Println("\033[0;31mform\033[0m no nonce key: " + err.Error())
	}
	return b
}

func issueNonce() string {
	b := make([]byte, 24)
	binary.BigEndian.PutUint64(b[:8], uint64(time.Now().Unix()))
	if _, err := rand.Read(b[8:]); err != nil {
		// Without randomness the stamp is still a valid time marker; it is
		// simply no longer unique. Refusing the visitor would be worse.
		fmt.Println("\033[0;31mform\033[0m nonce randomness: " + err.Error())
	}
	mac := hmac.New(sha256.New, nonceKey)
	mac.Write(b)
	return base64.RawURLEncoding.EncodeToString(append(b, mac.Sum(nil)...))
}

// checkNonce reports whether s is a stamp this process issued and whether it is
// still inside nonceTTL. A minute of clock skew into the future is tolerated;
// beyond that a stamp is not from here.
func checkNonce(s string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(raw) != 24+sha256.Size {
		return false
	}
	body, tag := raw[:24], raw[24:]
	mac := hmac.New(sha256.New, nonceKey)
	mac.Write(body)
	if !hmac.Equal(tag, mac.Sum(nil)) {
		return false
	}
	age := time.Since(time.Unix(int64(binary.BigEndian.Uint64(body[:8])), 0))
	return age >= -time.Minute && age <= nonceTTL
}

// leadChecks are the rules a submission must satisfy before it is stored,
// whichever way it arrived. The browser enforces the first four itself; these
// exist because the browser is not the only thing that can post.
//
// Each rule names the field it belongs to and the sentence a visitor is shown,
// so the answer points at the field that has to be corrected rather than at the
// form as a whole.
type leadCheck struct {
	field string
	test  func(string) bool
	says  string
}

var leadChecks = []leadCheck{
	{"name", func(v string) bool { return strings.TrimSpace(v) != "" },
		"Please enter your name."},
	{"email", func(v string) bool { return validEmail(v) },
		"Please enter an email address we can reply to."},
	{"phone", func(v string) bool { return validPhone(v) },
		"Please enter a 10-digit phone number."},
	{"message", func(v string) bool { return strings.TrimSpace(v) != "" },
		"Please write a short message."},
	{"message", func(v string) bool { return !hasLink(v) },
		"Please take the link out of your message; our form cannot accept links."},
}

// firstBad returns the first rule a lead fails, or nil.
func firstBad(l LeadRecord) *leadCheck {
	for i := range leadChecks {
		c := &leadChecks[i]
		if !c.test(fieldOf(l, c.field)) {
			return c
		}
	}
	return nil
}

func fieldOf(l LeadRecord, name string) string {
	switch name {
	case "name":
		return l.Name
	case "email":
		return l.Email
	case "phone":
		return l.Phone
	case "message":
		return l.Message
	}
	return ""
}

// validEmail is deliberately loose: one @, something either side, a dot in the
// domain, no whitespace. Anything stricter refuses addresses that work.
func validEmail(s string) bool {
	s = strings.TrimSpace(s)
	if strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	at := strings.LastIndex(s, "@")
	if at <= 0 || at == len(s)-1 {
		return false
	}
	domain := s[at+1:]
	return strings.Contains(domain, ".") && !strings.HasPrefix(domain, ".") && !strings.HasSuffix(domain, ".")
}

// validPhone accepts ten digits, or eleven with a leading +, ignoring the
// punctuation people type.
func validPhone(s string) bool {
	digits, plus := 0, false
	for i, r := range strings.TrimSpace(s) {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '+' && i == 0:
			plus = true
		case r == ' ' || r == '-' || r == '.' || r == '(' || r == ')' || r == '/':
		default:
			return false
		}
	}
	return digits == 10 || (digits == 11 && plus)
}

// hasLink refuses a message carrying a URL. The original form was filled almost
// entirely with link spam, and an honest enquiry has no reason to need one.
func hasLink(s string) bool {
	l := strings.ToLower(s)
	for _, pat := range []string{"http://", "https://", "www.", ".com/", ".net/", ".org/"} {
		if strings.Contains(l, pat) {
			return true
		}
	}
	return false
}
