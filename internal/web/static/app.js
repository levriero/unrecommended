const oneOff = ["added", "moved", "removed"];
let saving = false;

document.addEventListener("submit", (event) => {
	const form = event.target;

	if (form.matches("[data-toggle]")) {
		event.preventDefault();
		const video = form.closest("[data-video]");
		video.dataset.clicked = "";
		setSeen(video, !("seen" in video.dataset));
	} else if (form.matches("[data-in-place]")) {
		event.preventDefault();
		submitInPlace(form, event.submitter);
	}
});

// Browsers can go back to a page as it was left, without asking the server.
window.addEventListener("pageshow", (event) => {
	const unsent = document.querySelector("[name=url]")?.value;
	if (event.persisted && !unsent) location.reload();
});

document.addEventListener("DOMContentLoaded", () => {
	const watched = document.querySelector("[data-watch]:not([data-clicked])");
	if (watched && performance.getEntriesByType("navigation")[0]?.type === "navigate") setSeen(watched, true);
});

hideOneOffsFromAddress(location.href);

async function setSeen(video, seen) {
	if ("busy" in video.dataset) {
		video.dataset.next = seen;
		return;
	}
	video.dataset.busy = "";

	const form = video.querySelector("[data-toggle]");
	const action = form.action.replace(/(un)?seen$/, seen ? "seen" : "unseen");
	try {
		const response = await fetch(action, {method: "POST", headers: {Accept: "application/json"}});
		if (!response.ok) throw new Error(response.statusText);
		const unseen = await response.json();

		const label = seen ? "Mark unseen" : "Mark seen";
		video.toggleAttribute("data-seen", seen);
		form.action = action.replace(/(un)?seen$/, seen ? "unseen" : "seen");
		form.querySelector("[data-label]").textContent = label;
		const button = form.querySelector("button");
		if (button.title) button.title = label;

		for (const count of document.querySelectorAll("[data-count]")) {
			count.textContent = unseen[count.dataset.count];
		}
		document.querySelector(".toast[role=alert]")?.remove();
	} catch {
		showError(`Couldn’t mark the video ${seen ? "seen" : "unseen"}. Try again.`);
	} finally {
		delete video.dataset.busy;
		const next = video.dataset.next;
		delete video.dataset.next;
		if (next && (next === "true") !== ("seen" in video.dataset)) setSeen(video, next === "true");
	}
}

async function submitInPlace(form, submitter) {
	if (saving) return;
	saving = true;

	try {
		const response = await fetch(form.action, {
			method: "POST",
			body: new URLSearchParams(new FormData(form, submitter)),
		});
		if (!response.ok) throw new Error(response.statusText);

		const page = new DOMParser().parseFromString(await response.text(), "text/html");
		document.querySelector(".toast")?.remove();
		for (const part of [".bar", "main"]) {
			document.querySelector(part).replaceWith(page.querySelector(part));
		}
		const toast = page.querySelector(".toast");
		if (toast) document.body.append(toast);
		const channel = form.action.split("/").at(-2);
		const next = document.querySelector(".toast button") ?? document.querySelector(`[popovertarget="options-${channel}"]`);
		next?.focus({preventScroll: true});
		hideOneOffsFromAddress(response.url);
	} catch {
		const message = "Couldn’t save the change. Try again.";
		const undo = form.closest(".toast");
		if (undo) undo.querySelector("p").textContent = message;
		else showError(message);
	} finally {
		saving = false;
	}
}

function hideOneOffsFromAddress(address) {
	const url = new URL(address);
	for (const name of oneOff) url.searchParams.delete(name);
	if (url.href !== location.href) history.replaceState(history.state, "", url);
}

function showError(message) {
	document.querySelector(".toast")?.remove();
	const toast = document.createElement("div");
	toast.className = "toast";
	toast.role = "alert";
	const text = document.createElement("p");
	text.textContent = message;
	toast.append(text);
	document.body.append(toast);
}
