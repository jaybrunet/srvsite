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

	function initContactForm() {
		var button = document.getElementById('contact-submit');
		if (!button) return;
		var name = document.getElementById('contact-name');
		var email = document.getElementById('contact-email');
		var message = document.getElementById('contact-message');
		var done = document.getElementById('contact-done');
		var failed = document.getElementById('contact-failed');

		button.addEventListener('click', async function () {
			var n = name ? name.value.trim() : '';
			var e = email ? email.value.trim() : '';
			var m = message ? message.value.trim() : '';
			if (n.length < 1 || e.length < 3 || m.length < 2) {
				if (done) done.style.display = 'none';
				return;
			}
			// Thank the visitor only once the store has confirmed the lead.
			// The server answers "fail" when it would not save, and clearing
			// the fields on that would destroy the only copy the visitor has.
			// On failure the text is kept so retrying costs nothing.
			var stored = false;
			try {
				var resp = await sendForm('srvsite_contact', JSON.stringify({ name: n, email: e, message: m }));
				stored = (await resp.text()).trim() === 'ok';
			} catch (err) {
				stored = false;
			}
			if (!stored) {
				if (done) done.style.display = 'none';
				if (failed) failed.style.display = '';
				return;
			}
			if (failed) failed.style.display = 'none';
			flash(done, 4000);
			if (name) name.value = '';
			if (email) email.value = '';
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
