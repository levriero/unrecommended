document.addEventListener("submit", async (event) => {
	const form = event.target;
	if (event.defaultPrevented || !form.matches("form[data-dismiss]")) return;

	const card = form.closest("[data-video-card]");
	const button = event.submitter ?? form.querySelector("button");
	const error = card.querySelector("[data-dismiss-error]");
	const mode = form.dataset.dismiss;

	event.preventDefault();
	if (button.getAttribute("aria-disabled") === "true") return;

	const startingFocus = document.activeElement;
	button.setAttribute("aria-disabled", "true");
	error.textContent = "";
	try {
		const response = await fetch(form.action, {
			method: form.method,
			mode: "same-origin",
			redirect: "error",
			headers: {"X-Unrecommended-Response": mode},
			body: new URLSearchParams(new FormData(form, event.submitter)),
		});

		if (mode === "empty" && response.status === 204) {
			removeCard(card);
		} else if (mode === "card" && response.status === 200) {
			const fragment = document.createElement("template");
			fragment.innerHTML = await response.text();
			const replacement = fragment.content.firstElementChild;
			if (!replacement?.matches("[data-video-card]")) throw new Error("Expected a video card");

			const hadFocus = card.contains(document.activeElement);
			card.replaceWith(replacement);
			if (hadFocus) {
				const next = replacement.querySelector("[data-video-unseen]") ??
					replacement.querySelector("[data-video-open]");
				next.focus({preventScroll: true});
			}
		} else {
			throw new Error("Could not mark video seen");
		}
	} catch {
		const stillAtAction = document.activeElement === startingFocus && inViewport(button);
		error.textContent = "Couldn’t confirm the video was marked seen. Try again or refresh the page.";
		if (stillAtAction) error.scrollIntoView({block: "nearest"});
	} finally {
		button.removeAttribute("aria-disabled");
	}
});

function removeCard(card) {
	const active = document.activeElement;
	const hadFocus = card.contains(active);
	const keepFocusVisible = hadFocus && inViewport(active);
	const grid = card.parentElement;
	const neighbour = card.nextElementSibling ?? card.previousElementSibling;
	card.remove();

	let next;
	if (neighbour) {
		next = neighbour.querySelector("[data-dismiss] button:not([aria-disabled])") ??
			neighbour.querySelector("[data-video-open]");
	} else {
		next = document.querySelector("[data-dismiss-empty]");
		grid.remove();
		next.hidden = false;
	}
	if (hadFocus) {
		next.focus({preventScroll: true});
		if (keepFocusVisible) next.scrollIntoView({block: "nearest"});
	}
}

function inViewport(element) {
	const rect = element.getBoundingClientRect();
	return rect.bottom > 0 && rect.top < window.innerHeight;
}
