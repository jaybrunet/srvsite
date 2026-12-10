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

	// The contact form's client half. Two layers of checking, in the order a
	// visitor meets them:
	//   - the browser's own. The inputs carry required/type and the form is NOT
	//     novalidate, so pressing Send on an empty form shows the native
	//     "Please fill out this field" bubble on the first empty field and posts
	//     nothing at all.
	//   - this file's. Rules the browser cannot express -- ten phone digits, no
	//     link in the message -- are reported the same way, as a bubble on the
	//     field that failed, not as a sentence somewhere else on the page.
	// A refusal must never scroll the visitor away from the field they are
	// correcting, so nothing here moves the page.
	function initContactForm() {
		var form = document.getElementById('contact-form');
		if (!form) return;
		var button = document.getElementById('contact-submit');
		if (!button) return;
		var name = document.getElementById('contact-name');
		var email = document.getElementById('contact-email');
		var phone = document.getElementById('contact-phone');
		var message = document.getElementById('contact-message');
		var done = document.getElementById('contact-done');
		var failed = document.getElementById('contact-failed');

		function digits(s) { return (s.match(/\d/g) || []).length; }

		// Each rule names its field and the sentence the browser shows in its
		// own bubble, so the visitor is told where the problem is.
		var rules = [
			{ el: name, test: function (v) { return v.trim() !== ''; },
			  says: 'Please enter your name.' },
			{ el: email, test: function (v) { return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(v.trim()); },
			  says: 'Please enter an email address we can reply to.' },
			{ el: phone, test: function (v) { return digits(v) === 10 || (digits(v) === 11 && v.trim().charAt(0) === '+'); },
			  says: 'Please enter a phone number with 10 digits.' },
			{ el: message, test: function (v) { return v.trim() !== ''; },
			  says: 'Please write a short message.' },
			{ el: message, test: function (v) { return !/https?:\/\/|www\.|\.com\//i.test(v); },
			  says: 'Please take the link out of your message; our form cannot accept links.' }
		];

		// A custom message sticks to its field until it is cleared, so editing
		// has to clear it or the next submit fails on a stale bubble.
		[name, email, phone, message].forEach(function (el) {
			if (el) el.addEventListener('input', function () { el.setCustomValidity(''); });
		});

		button.addEventListener('click', async function () {
			if (button.disabled) return;

			// The browser has already refused an empty required field before this
			// handler could run; these cover what it cannot check.
			for (var i = 0; i < rules.length; i++) {
				var el = rules[i].el;
				if (!el) continue;
				if (!rules[i].test(el.value)) {
					el.setCustomValidity(rules[i].says);
					if (el.reportValidity) el.reportValidity();
					el.focus();
					if (done) done.style.display = 'none';
					return;
				}
				el.setCustomValidity('');
			}

			var n = name ? name.value.trim() : '';
			var e = email ? email.value.trim() : '';
			var p = phone ? phone.value.trim() : '';
			var m = message ? message.value.trim() : '';

			button.disabled = true;
			// Thank the visitor only once the store has confirmed the lead. The
			// server answers "fail" when it would not save, and clearing the
			// fields on that would destroy the only copy the visitor has. On
			// failure the text is kept so retrying costs nothing.
			var answer = '';
			try {
				var stamp = (await (await fetch((document.body.getAttribute('data-base-path') || '') + '/form',
					{ cache: 'no-store' })).text()).trim();
				var resp = await sendForm('srvsite_contact',
				JSON.stringify({ name: n, email: e, phone: p, message: m, nonce: stamp }));
				answer = (await resp.text()).trim();
			} catch (err) {
				answer = '';
			}
			button.disabled = false;

			if (answer !== 'ok') {
				if (done) done.style.display = 'none';
				if (failed) {
					// fail:<field>:<sentence> names the field to blame; a bare
					// "fail" is a storage problem, not the visitor's typing.
					var parts = answer.split(':');
					failed.textContent = parts.length >= 3
						? parts.slice(2).join(':')
						: 'Sorry, that did not send. Please try again.';
					failed.style.display = '';
				}
				return;
			}
			if (failed) failed.style.display = 'none';
			flash(done, 4000);
			if (name) name.value = '';
			if (email) email.value = '';
			if (phone) phone.value = '';
			if (message) message.value = '';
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
