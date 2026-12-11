<script>
/* ---------------------------------------------------------------------------
   foot.js -- the site's only script, and plain modern JavaScript with no
   library. SRVsite used to load jQuery 4 and then a jQuery-ready handler; this
   file does the same three jobs with the DOM API directly:

     * client-key login      (#license-input / #license-submit-input)
     * generic contact form  (#contact-name / -email / -message / -submit)
     * scale-to-fit layout   (fits #top to the viewport, capped at 1400px)

   Everything is looked up defensively: a page that does not contain one of
   these forms simply skips that part.
   --------------------------------------------------------------------------- */
(function () {
	'use strict';

	// Send one JSON key/value pair to the server's /form endpoint. The part of
	// the key after the last underscore is the "category" the server switches on
	// (see handleForm in srvsite.go).
	function sendForm(key, value) {
		var body = {};
		body[key] = String(value);
		var action = document.body.getAttribute('data-base-path') || '';
		return fetch(action + '/form', {
			method: 'POST',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify(body)
		});
	}

	// Show an element for a moment, then fade it out (the jQuery version used
	// .show().delay(3333).fadeOut()).
	function flash(el, ms) {
		if (!el) return;
		el.style.transition = 'none';
		el.style.opacity = '1';
		el.style.display = '';
		clearTimeout(el._srvTimer);
		el._srvTimer = setTimeout(function () {
			el.style.transition = 'opacity .5s ease';
			el.style.opacity = '0';
			setTimeout(function () {
				el.style.display = 'none';
			}, 500);
		}, ms);
	}

	function initLogin() {
		var input = document.getElementById('license-input');
		var button = document.getElementById('license-submit-input');
		if (!input || !button) return;

		button.addEventListener('click', async function () {
			var key = input.value.trim();
			var message = button.parentNode.querySelector('div');
			if (key.length < 6) {
				flash(message, 3333);
				return;
			}
			try {
				var resp = await sendForm('chat_0_login', key);
				var body = (await resp.text()).trim();
				// The server sets the session cookie; only redirect on success.
				if (body === 'ok') {
					window.location.href = 'members';
				} else {
					flash(message, 3333);
				}
			} catch (e) {
				flash(message, 3333);
			}
		});

		// Enter submits, exactly like clicking Login (the old script swallowed
		// Enter in the small inputs).
		input.addEventListener('keydown', function (e) {
			if (e.key === 'Enter') {
				e.preventDefault();
				button.click();
			}
		});
	}

	// The contact form's client half. The browser is not asked to validate:
	// novalidate is set here, so the sentence a visitor reads is one this page
	// wrote for this form, drawn by the page itself (a browser's own bubble
	// cannot be styled and takes the browser's colours).
	//
	// A refusal is explained exactly once. The tooltip beside the field is the
	// explanation whenever that field is on screen; when it is not (a short
	// window, form scrolled past), the same sentence goes in the answer line
	// beside the Send button -- a bubble with no field under it explains
	// nothing. Nothing here calls scrollIntoView: focus uses preventScroll, so
	// pressing Send never moves the page.
	function initContactForm() {
		var form = document.getElementById('contact-form');
		if (!form) return;
		var button = document.getElementById('contact-submit');
		if (!button) return;
		var response = document.getElementById('contact-response');

		form.setAttribute('novalidate', '');

		var name = document.getElementById('contact-name');
		var email = document.getElementById('contact-email');
		var phone = document.getElementById('contact-phone');
		var message = document.getElementById('contact-message');

		function digits(s) { return (s.match(/\d/g) || []).length; }

		// Each rule names its field and the sentence to show.
		var rules = [
			{ el: name, test: function (v) { return v.trim() !== ''; },
			  says: 'Please enter your name.' },
			{ el: email, test: function (v) { return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(v.trim()); },
			  says: 'Please enter your email address.' },
			{ el: phone, test: function (v) { return digits(v) === 10 || (digits(v) === 11 && v.trim().charAt(0) === '+'); },
			  says: 'Please enter a 10-digit phone number.' },
			{ el: message, test: function (v) { return v.trim() !== ''; },
			  says: 'Please write a short message.' },
			{ el: message, test: function (v) { return !/https?:\/\/|www\.|\.com\//i.test(v); },
			  says: 'Please take the link out of your message; our form cannot accept links.' }
		];

		// The tooltip needs room under its field (one line plus the gap) to
		// belong to it. A field within that distance of the top or bottom edge
		// is off screen as far as the visitor is concerned.
		var TIP_ROOM = 40;

		function fieldVisible(el) {
			var r = el.getBoundingClientRect();
			return r.height > 0 && r.top >= 0 && r.bottom + TIP_ROOM <= window.innerHeight;
		}

		function say(text, ok) {
			if (!response) return;
			response.textContent = text;
			// An empty line is neither a success nor a failure.
			response.className = text ? 'srv-response ' + (ok ? 'srv-ok' : 'srv-err') : 'srv-response';
		}

		// The browser no longer reveals a refused field once novalidate is set,
		// so focus does it -- with preventScroll, because the caret belongs in
		// the field while the visitor reads the message where it already is.
		function refuse(el) {
			el.focus({ preventScroll: true });
		}

		// The refusal box: white on the dark form, placed in page coordinates so
		// it belongs to the field it explains and scrolls away with it.
		var tip = document.createElement('div');
		tip.className = 'srv-tip';
		tip.setAttribute('role', 'alert');
		tip.hidden = true;
		// A child of <html>, not <body>: initScaler() scales the body to fit
		// narrow windows, and a transformed ancestor becomes the containing
		// block for position:absolute -- the tip would be placed against the
		// scaled body, not the page, and land off screen.
		document.documentElement.appendChild(tip);

		// Placed once, when the refusal is shown. Scrolling then carries it
		// with the field; the listener is only for the hand-over, when the
		// field has left the window and the answer line takes over.
		var tipField = null, tipText = '';
		// The tip answers the refusal that is on screen now, so it does not stay
		// for the life of the page: it fades out after TIP_MS. Both timers are
		// cancelled by hideTip, so a new refusal starts a fresh five seconds.
		var TIP_MS = 5000, TIP_FADE_MS = 400;
		var tipTimer = 0, tipFadeTimer = 0;

		// Read here, not at load: a visitor can turn the preference on while reading.
		function fades() {
			return !(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
		}

		function hideTip() {
			clearTimeout(tipTimer);
			clearTimeout(tipFadeTimer);
			tip.style.transition = '';
			tip.style.opacity = '';
			tip.hidden = true;
			tip.textContent = '';
			tipField = null;
		}

		// The fade is the last thing before hidden, never a replacement for it.
		function fadeTip() {
			tipTimer = 0;
			if (tip.hidden) return;
			if (!fades()) {
				hideTip();
				return;
			}
			tip.style.transition = 'opacity ' + TIP_FADE_MS + 'ms ease';
			tip.style.opacity = '0';
			tipFadeTimer = setTimeout(hideTip, TIP_FADE_MS);
		}

		// The field has left the window, so the box has left with it: the same
		// sentence goes to the answer line, which is still on screen.
		function handOver() {
			hideTip();
			say(tipText, false);
		}

		function placeTip() {
			if (!tipField || tip.hidden) return;
			if (!fieldVisible(tipField)) {
				handOver();
				return;
			}
			// Page coordinates, not window ones: scrolling then moves the box
			// and its field by the same pixels instead of pinning the box to
			// the screen.
			var r = tipField.getBoundingClientRect();
			var sx = window.scrollX || 0, sy = window.scrollY || 0;
			var h = tip.offsetHeight, w = tip.offsetWidth;
			// Above the field when the window has no room below it, then inside
			// the window either way: a box with its words cut off explains
			// nothing. Expressed in page coordinates, so it is the window's
			// edges now (scrollY), not the page's.
			var top = r.bottom + 6 + h > window.innerHeight ? r.top + sy - h - 6 : r.bottom + sy + 6;
			top = Math.min(top, sy + window.innerHeight - h - 4);
			var left = Math.min(r.left + sx, sx + document.documentElement.clientWidth - w - 4);
			tip.style.top = Math.round(Math.max(sy + 4, top)) + 'px';
			tip.style.left = Math.round(Math.max(sx + 4, left)) + 'px';
		}

		// A scroll moves the field and the box together, so the only thing it
		// can change is the hand-over.
		function checkTip() {
			if (tipField && !tip.hidden && !fieldVisible(tipField)) handOver();
		}

		function showTip(el, text) {
			hideTip();      // also cancels the previous tip's timers
			tipText = text;
			tipField = el;
			tip.textContent = text;
			tip.hidden = false;
			placeTip();
			tipTimer = setTimeout(fadeTip, TIP_MS);
		}

		// Passive: both only read the layout. A resize re-places the box because
		// it moves the field in the page -- in the next frame, since
		// initScaler() rescales the body from its own resize listener.
		window.addEventListener('scroll', checkTip, { passive: true });
		window.addEventListener('resize', function () { requestAnimationFrame(placeTip); },
			{ passive: true });

		// A custom message sticks to its field until it is cleared, so editing
		// has to clear it or the next Send fails on a stale message.
		[name, email, phone, message].forEach(function (el) {
			if (!el) return;
			el.addEventListener('input', function () {
				el.setCustomValidity('');
				hideTip();
				// The refusal it caused is no longer true once the text changes.
				if (response && response.classList.contains('srv-err')) say('', true);
			});
		});

		button.addEventListener('click', async function () {
			if (button.disabled) return;

			for (var i = 0; i < rules.length; i++) {
				var el = rules[i].el;
				if (!el) continue;
				if (!rules[i].test(el.value)) {
					el.setCustomValidity(rules[i].says);
					refuse(el);
					// One message, never two.
					if (fieldVisible(el)) {
						showTip(el, rules[i].says);
						say('', true);
					} else {
						hideTip();
						say(rules[i].says, false);
					}
					return;
				}
				el.setCustomValidity('');
			}

			var n = name ? name.value.trim() : '';
			var e = email ? email.value.trim() : '';
			var p = phone ? phone.value.trim() : '';
			var m = message ? message.value.trim() : '';
			var hp = document.getElementById('contact-website');

			button.disabled = true;
			var label = button.value;
			button.value = 'Sending\u2026';
			hideTip();
			say('', true);

			// Thank the visitor only once the store has confirmed the lead. The
			// server answers "fail" when it would not save, and clearing the
			// fields on that would destroy the only copy the visitor has. On
			// failure the text is kept so retrying costs nothing.
			var answer = '';
			try {
				var stamp = (await (await fetch((document.body.getAttribute('data-base-path') || '') + '/form',
					{ cache: 'no-store' })).text()).trim();
				var resp = await sendForm('srvsite_contact',
					JSON.stringify({ name: n, email: e, phone: p, message: m,
						website: hp ? hp.value : '', nonce: stamp }));
				answer = (await resp.text()).trim();
			} catch (err) {
				answer = '';
			}
			button.disabled = false;
			button.value = label;

			if (answer !== 'ok') {
				// fail:<field>:<sentence> names the field to blame and repeats
				// the rule the server applied, so the visitor is told the same
				// thing however the body got past the script. A bare "fail" is
				// a storage problem, not the visitor's typing.
				var parts = answer.split(':');
				if (parts.length >= 3) {
					say(parts.slice(2).join(':'), false);
				} else {
					say('Sorry, that did not send. Please try again.', false);
				}
				return;
			}
			say('Thank you \u2014 your message has been sent. We will get back to you shortly.', true);
			[name, email, phone, message].forEach(function (el) { if (el) el.value = ''; });
			if (hp) hp.value = '';
		});

		if (email) {
			email.addEventListener('keydown', function (ev) {
				if (ev.key === 'Enter') {
					ev.preventDefault();
					button.click();
				}
			});
		}
	}

	// Fit the fixed-width page (#top) into the viewport, capped at 1400px. The
	// old script did this from jQuery's resize handler; a CSS transform is all
	// it ever needed.
	function initScaler() {
		var top = document.getElementById('top');
		if (!top) return;

		function apply() {
			var width = top.offsetWidth;
			if (!width) return;
			var windowWidth = document.documentElement.clientWidth;
			if (windowWidth > 1400) windowWidth = 1400;
			var r = windowWidth / width;
			if (r > 1) {
				document.body.style.transformOrigin = 'top center';
				document.body.style.overflowX = 'hidden';
			} else if (r < 1) {
				document.body.style.transformOrigin = 'top left';
			}
			document.body.style.transform = 'scale(' + r + ')';
		}

		window.addEventListener('resize', apply, { passive: true });
		apply();
	}

	// The blog page's runtime (defined by the blog body itself) is started once
	// the document is ready; it used to hang off jQuery's $(...).
	function initBlog() {
		if (typeof window.srvInitBlog === 'function') {
			window.srvInitBlog();
		}
	}

	function init() {
		initLogin();
		initContactForm();
		initScaler();
		initBlog();
	}

	if (document.readyState === 'loading') {
		document.addEventListener('DOMContentLoaded', init);
	} else {
		init();
	}
})();
</script>
