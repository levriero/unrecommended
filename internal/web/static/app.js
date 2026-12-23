document.addEventListener("submit", (event) => {
	const form = event.target;

	if (form.matches("[data-toggle]")) {
		event.preventDefault();
		const video = form.closest("[data-video]");
		video.dataset.clicked = "";
		setSeen(video, !("seen" in video.dataset));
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

hideAddedFromAddress();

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

function hideAddedFromAddress() {
	const url = new URL(location.href);
	url.searchParams.delete("added");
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
