# SRVsite

**SRVsite** is a tiny, database-free website engine written in Go. It keeps
its configuration in **TOML**, its users in **users.json** and its content in
plain **.srv** files — no database, no build step, no framework. Adding a page
is one `[[pages]]` block in `srvsite.toml` plus a body file.

* Version 0.89 by Jay Brunet <jay@pjbrunet.com>
* SRVsite comes with ABSOLUTELY NO WARRANTY; See GPLv2
  <https://www.gnu.org/licenses/old-licenses/gpl-2.0.html>

> **For technical support or managed hosting, visit [SRVpress.com](https://srvpress.com).**
> SRVsite is sponsored by SRVpress.com, a small hosting provider that has
> hosted websites (and WordPress) since the 1990s.

---

## Screenshot

![The SRVsite homepage](assets/screenshot.jpg)

The homepage rendered by SRVsite: config-driven pages, the client-key login
and the generic contact form.

## Purpose

SRVsite renders every page at request time by concatenating a handful of
small template files:

```
head.srv  +  top.srv  +  nav.srv  +  <page body>  +  foot.srv  +  foot.js
```

The page body comes from a `.srv` file named by the page's `[[pages]]` block.
A page may also name an **optional config file** whose *shape* tells the
engine what kind of page it is — a `[[posts]]` array makes it a **blog**, and
the post cards and reader are then generated from that config. The same
mechanism can be extended to other page kinds (see `feature-ideas.md`).

Everything is deliberately minimal: no database, few dependencies, no
JavaScript framework, and page content files may contain any HTML/CSS/JS
(including `{{`) because the body is injected as template **data**, never as
template source.

## Features

* **Pages from config** — one `[[pages]]` block per page and nav tab.
* **Blog pages** — data-driven posts, preview cards, deep links (`/blog#id`),
  optional per-post image and audio narration.
* **Client-key login** — identity is proven once by a key, then carried by an
  `HttpOnly`/`Secure`/`SameSite` session cookie. `/members` is 404 to guests.
* **Persistent sessions** — sessions survive a restart via `sessions.json`
  (written `0600`, atomically).
* **Login blocklist** — three failed logins from one address block it
  permanently, recorded in a plain-text file you can edit by hand.
* **Spam-resistant contact form** — Name, Email, Phone and Message, appended to
  `leads.json` and (if configured) emailed. A submission must carry the stamp the
  page handed out, pass the field rules (ten phone digits, no links in the
  message) and leave the hidden honeypot empty. A refusal is explained once, by
  a box drawn under the field that needs fixing (the browser's own bubble cannot
  be styled), or beside Send when that field is off screen — and pressing Send
  never scrolls the page. The box is placed in the page, so it scrolls with its
  field rather than hovering over the screen, and it fades out after five
  seconds.
* **Reverse-proxy friendly** — speaks plain HTTP; a proxy such as Caddy
  terminates TLS and forwards to the configured port.

## Dependencies

* **Go** 1.26 or newer (built and tested with Go 1.27).
* **github.com/BurntSushi/toml** v1.6.0 — the only third-party Go dependency.
* A local `mail` command (e.g. from the `mailx` package) **only** if you set
  `leads_email`; otherwise it is not used.

No JavaScript library is required. The engine ships one small, dependency-free
script (`foot.js`, plain modern JavaScript) for the client-key login, the
contact form and the scale-to-fit layout. Page bodies may of course load
whatever they need.

## Installation

```sh
# 1. Fetch dependencies (once).
go mod download

# 2. Build.
go build -o srvsite .

# 3. Create the login file from the shipped example (it is git-ignored, so
#    a real deployment keeps its own copy out of version control).
cp users.json.example users.json
chmod 600 users.json

# 4. Run it. It listens on the port set in srvsite.toml.
./srvsite
```

Then browse to <http://localhost:8080/> (or whichever port you set).

### Running behind a reverse proxy

SRVsite listens on plain HTTP, on the **loopback interface only**
(`127.0.0.1`, not every interface), so the proxy is the only way in. Put a
proxy in front of it to terminate TLS. Example (Caddy), serving SRVsite under
a subdirectory:

```
example.com {
	handle /demo/* {
		reverse_proxy localhost:8080
	}
}
```

Caddy's `handle` forwards the path **untrimmed** (`/demo/blog` reaches SRVsite as
`/demo/blog`). Its sibling `handle_path` strips the prefix instead (`/blog`).
Either is fine — set `base_path = "/demo"` for both — but know which one you
wrote, because they are the two styles in the table below.

Set `base_path = "/demo"` in `srvsite.toml` when you mount the site
under a subdirectory like this, so that links, asset URLs and the AJAX
endpoints all resolve through the prefix. Leave it `""` when serving from
the root.

**The config and the proxy are two halves of one setting; keep them in step.**
`base_path` is what the *browser* is told, and it is not optional: with the
site mounted at `example.com/demo/` but `base_path = ""`, the page tells
`foot.js` that the endpoints are at `/form` and `/logout`, and the login form
posts to `example.com/form` — the domain root, a different application — while
the page itself still loads normally. The symptom is a site that renders
correctly from the subdirectory but whose login and contact form silently do
nothing.

Both common proxy styles work:

| Proxy forwards | `base_path` | Notes |
| --- | --- | --- |
| `/demo/x` untrimmed | `"/demo"` | e.g. `reverse_proxy` with no rewrite. |
| `/x` (prefix stripped) | `"/demo"` | e.g. Caddy's `strip_path_prefix`. The engine still answers with prefixed URLs and redirects. |

The prefix is matched as a whole path segment, and a trailing-slash redirect
keeps it, so `/demo/blog/` → `/demo/blog` whichever way the proxy forwards.

> If the site is reachable at both the root and a subdirectory at once, only
> one of them can be correct: `base_path` is a single value. Serve it one way.

`localhost` in the proxy configuration resolves to `127.0.0.1`, so the example
above works unchanged. Because the port is not reachable from other machines,
any client that does reach SRVsite has necessarily come through the proxy;
that is what makes the proxy header trusted below.

### Restarting

The config (`srvsite.toml`) is read once at startup, so changing it needs a
restart. Content is re-read per request, so editing `.srv` files, content files
or assets does **not**. How you keep the process running — a terminal, a service
manager, a restart-on-change tool — is up to you; SRVsite itself does not assume
one.

## Failed logins and the blocklist

Three failed logins from one address block that address **permanently**. There
is no CAPTCHA and no slowdown: an address that has proven it is guessing is
simply refused.

Blocked addresses are listed in `blocked_ips.txt` in the site directory, one
per line, in plain text:

```
203.0.113.7   2026-11-29 00:51:12  3 failed logins
```

To let someone back in, **delete their line and restart the server**. The file
is read once at startup and appended to when a new address is blocked, so it is
safe to edit by hand; lines starting with `#` are notes, and the header of the
file says the same thing. It is git-ignored: it is deployment state, not code.

A blocked address is answered exactly like a wrong key, so the block is not
advertised to whoever it stopped. The block covers both the login and the
contact form: an address that is guessing license keys cannot fill the inbox
either.

> **The address it blocks is taken from the last entry of `X-Forwarded-For`,
> the value the proxy appends.** `X-Real-Ip` is deliberately not trusted: a
> proxy may pass a client-supplied value straight through (Caddy does unless
> told otherwise), which would let a client choose the address it is blocked
> by. This only holds because SRVsite binds to loopback: anything that can
> reach the port can set its own headers, and a client talking to the port
> directly could pick the address it is blocked by, or dodge a block entirely
> by varying the header. If a request arrives with no proxy header at all, the
> real peer address is used, which is correct for a loopback peer.

## Configuration (`srvsite.toml`)

| Key | Meaning |
| --- | --- |
| `port` | TCP port to listen on (default `8080`). |
| `site_title` | Rendered as `{{.SiteTitle}}` (the `<title>` and the logo). |
| `base_path` | Optional URL prefix when served from a subdirectory (e.g. `"/demo"`). Leave `""` to serve from `/`. |
| `leads_email` | Where contact-form notifications are emailed. `""` disables email. |
| `[[pages]]` | One block per page: `url`, `name`, `page_head`, `pick_file`, optional `config`. |

The **first** `[[pages]]` block is the homepage; pages appear in the nav in
the order they are listed.

## Client keys (dummy credentials)

`users.json.example` ships with two **example** users. Copy it to `users.json`
to log in. These keys are intentionally different from any real deployment and
**must be changed** before real use:

| sale_id | license_key | comment |
| --- | --- | --- |
| `DEMO-0001` | `DEMO0001-11111111-22222222-33333333` | example user |
| `DEMO-0002` | `DEMO0002-44444444-55555555-66666666` | example user |

A key must be **6 to 128 characters** (`minLicenseKeyLen` / `maxLicenseKeyLen`
in `srvsite.go`). Those are sanity bounds on a key-shaped string, not a format:
this engine mints no keys of its own, so the format is whatever SRVpress, Gumroad
or whoever sold the key uses, and the lookup in `users.json` is the real check.
Log in from the homepage; on success you are redirected to the members page at
`/members`.

A login POST may carry several `*_login` fields. All of them are tried, in sorted
name order, so a body with a valid key anywhere in it succeeds and only a body
with no valid key counts as a failed login. The body decides how many fields
there are, so the work must not grow with them: the request reads `users.json`
exactly once however many keys it carries, and writes one console line -- one,
not one per candidate. A failure still counts as a failure even when it is the
one line, so ten thousand candidates is one missed login towards the block, not
ten thousand and not zero.

That one line reports the whole body, not one key. A key-shaped miss outranks a
malformed one: a body carrying both `ABCDE` and a plausible-looking key was
guessing, so it is logged `invalid`, not `bad`. `bad` means every candidate was
too short or too long to be in `users.json` at all. The same word goes to the
console and to `login.log`.

The same rule covers `/form` fields that are not logins. A form sends one
key/value pair, so one post is at most one contact submission: a body carrying
783 `*_contact` fields saves one lead, writes one `contact.log` line and sends
one email, not 783 of each.

> There is **no admin role** and **no built-in user editor** in this version —
> `users.json` is edited by hand. It is **git-ignored** (only the
> `.example` file is committed), so a real deployment's keys never reach the
> repository. Keep it readable only by the account that runs the site
> (`chmod 600 users.json`). `sessions.json`, `leads.json` and `*.log` are
> git-ignored for the same reason.

## Files

| File | Role |
| --- | --- |
| `srvsite.go` | The server: pages, content, logins, contact form. |
| `ipblock.go` | Login blocking: the failed-login counter, loading and appending `blocked_ips.txt`, and the client address taken from `X-Forwarded-For`. |
| `leadform.go` | Contact-form rules: the stamp (`/form` answers GET with an HMAC nonce), the field checks and the sentences a refusal is explained with. |
| `srvsite.toml` | Port, site title, contact address, pages. |
| `head.srv`, `top.srv`, `nav.srv`, `foot.srv` | Page chrome. |
| `home.srv`, `members.srv`, `blog.srv` | Page bodies. |
| `blog.toml`, `blog/` | Blog config and post bodies. |
| `users.json` | License-key records (source of truth for logins). Git-ignored. |
| `blocked_ips.txt` | Addresses blocked for repeated failed logins. Plain text, editable. Git-ignored. |
| `users.json.example` | Template for `users.json`, with the public demo keys. |
| `assets/style.css` | The single source of truth for the colour palette. |
| `assets/srvsite-sign.jpg` | The SRVsite wall sign: page banner and post title image. |
| `assets/screenshot.jpg` | Screenshot used by this README. |
| `foot.js` | The engine's own script (no library): login, contact form, scale-to-fit. |

## Release version history

* **v0.89** — The refusal box belongs to the page, not to the screen. It is
  placed in page coordinates, so scrolling carries it away with the field it
  explains instead of pinning it over whatever moved into its place. Scrolling
  the field out of the window still hands the sentence to the line above Send,
  and a resize puts the box back on its field (the body is rescaled, so the
  field moves in the page). Nothing else about the refusal changed: one
  sentence, five seconds, no page movement.

* **v0.88** — The refusal box clears itself. It is shown for five seconds, fades
  over 0.4 s, and is then removed from the page (hidden, with no text) rather
  than left invisible: a box that stays is in the way of the next refusal and
  reads to assistive technology as if the refusal were still true. A new
  refusal starts its own five seconds, and editing the field still clears it at
  once. A visitor who has asked for reduced motion gets no fade, but the box
  still clears on the same five seconds.

* **v0.87** — Mounting the site under a subdirectory (`base_path`) works with
  the proxy styles people actually use. Two faults, both of the same kind:
  the engine answered with a path it had received from behind the proxy, not
  one the browser could use. A trailing slash now redirects to the prefixed
  path (`/blog/` → `/demo/blog`, not `/blog`, which left the mounted site and
  landed on whatever the domain root served); and the prefix is matched as a
  whole path segment, so with `base_path = "/demo"` a request for
  `/demolition` is a clean 404 rather than this site's `/lition`. Both are
  idempotent, so a proxy that forwards the prefix untouched behaves as it did.
  Also removed: `setNonceCookie`/`stamped` and `blockedIPList`, left over from
  a removed no-JavaScript fallback and admin page, and a comment that
  described the fallback as if it still existed.

* **v0.86** — The contact form explains a refusal itself, once. `foot.js` sets
  `novalidate` and checks every field, so the sentence a visitor reads is the
  one written for this form: a box drawn under the failing field, instead of
  the browser's unstylable bubble. When the field is off
  screen (a short window, the form scrolled past) the same sentence goes in an
  answer line above Send, and never both. Nothing calls `scrollIntoView`, so
  pressing Send leaves the page where it is. The form's own success and failure
  messages became that one answer line, and the honeypot's value is now sent
  with the lead so the server can answer a filled one. Also: the tooltip is
  appended to `<html>`, because the scale-to-fit transform on `<body>` turns
  the body into the containing block for `position:fixed`; and `leadform.go`
  and `foot.js` now use the same sentence for a bad phone number. And an
  empty `sessions.json` -- a fresh deployment -- no longer prints a parse error
  on startup.

* **v0.85** — The contact form is worth filling in and not worth spamming.
  It asks for Name, Email, Phone and Message (`phone` is new on `LeadRecord`;
  the stamp and the honeypot are cleared before a record is written, so neither
  ever lands in `leads.json`). `/form` now answers GET with a stamp: an
  HMAC over a timestamp and random bytes, valid for 15 minutes, which
  `foot.js` fetches when Send is pressed and sends inside the lead. A POST
  without one is refused before anything is stored, mailed or logged — posting
  straight at `/form` is what the bulk senders do, and against the 67 recorded
  spam submissions on the site this was built for, the stamp alone stopped all
  67. The key is still `srvsite_contact`: `formCatOf` splits it on the last
  underscore and a base64url stamp contains one, which is why the stamp travels
  inside the JSON. Field rules the browser cannot express are reported as a
  native bubble on the field that failed (`fail:<field>:<sentence>`), the
  `required` attributes are now on the inputs, and the honeypot is in the
  markup. `handleForm` still answers 400 for a body it cannot parse, so a broken
  sender is still told apart from a bulk one.

* **v0.84.1** — One post is one event, everywhere in `/form`, not just for
  logins. The catch-all branch ran per field, so a 64 KB body carrying 783
  `*_contact` fields saved 783 leads, appended 783 `contact.log` lines and would
  have sent 783 emails; a body of junk fields printed one console line per
  field. Both now handle one field per post, chosen in sorted name order. The
  login line's verdict also describes the whole body now: a key-shaped miss
  outranks a too-short one, so a guessing post is `invalid` however its fields
  sort, and `login.log` gets the same word as the console (it used to say
  `invalid` for everything, including bodies reported as `bad`).
* **v0.84** — Login is handled once, before the form loop, and no longer from
  inside a map walk: every `*_login` field is tried in sorted order against ONE
  read of `users.json`, so a valid key is never beaten by a sibling field and a
  body with thousands of fields costs no more than a body with one, and prints
  one line, so the log cannot be grown from a request. Keys are sanity-checked
  as 6-128 characters instead of exactly 35, so a key from another seller
  (Gumroad's are 36) is no longer refused.
* **v0.83** — Listens on loopback only. The port set in `srvsite.toml` is bound
  to `127.0.0.1` instead of every interface, so the reverse proxy is the only
  route in and the proxy header used for login blocking cannot be supplied by
  the client. No proxy configuration change is needed: the documented
  `reverse_proxy localhost:PORT` keeps working.
* **v0.82** — Login blocking. Three failed logins from one address block it
  permanently, recorded in the plain-text `blocked_ips.txt` (git-ignored, hand
  editable — delete the line and restart to unblock). Failed attempts no longer
  cost an unlimited number of `users.json` reads and `login.log` appends. The
  client address comes from the last `X-Forwarded-For` entry; `X-Real-Ip` is no
  longer read anywhere, including in the contact-form notification email, where
  a proxy that passed a client-supplied value through made it forgeable. The
  `/form` body is capped (413 above 64 KB), so one POST can no longer push an
  arbitrary blob into `leads.json`.
* **v0.81** — No JavaScript library. The bundled jQuery 4 build and the
  Google Fonts stylesheet are gone, so the engine has a single third-party
  dependency (the TOML parser) and loads nothing from any other origin:
  `foot.js` does the client-key login, the contact form and the scale-to-fit
  layout in plain modern JavaScript, the blog runtime uses
  `DOMContentLoaded`, and the Content-Security-Policy no longer whitelists
  Google Fonts. Also new: a wall-sign banner and post image, Arial throughout
  the page headings and logo, nav tabs that centre their label vertically, a
  margin around the members panel, real sample copy in place of the
  placeholder blog text, and `users.json.example`. `users.json` itself is now
  git-ignored, so a real deployment's keys cannot be committed by accident.
  `assets/style.css` was also cut down: the rules left over from the removed
  web font and from page elements this version no longer ships are gone.
* **v0.8** — First open-source release. Generic engine (config-driven pages,
  blog subsystem, client-key login with persistent sessions, generic contact
  form), minimal assets, and a plain-text logo. All branding, media and the
  business-specific admin/license tooling removed.

## License

GPLv2. SRVsite comes with ABSOLUTELY NO WARRANTY; see
<https://www.gnu.org/licenses/old-licenses/gpl-2.0.html>.

*Version 0.89 by Jay Brunet <jay@pjbrunet.com>*
