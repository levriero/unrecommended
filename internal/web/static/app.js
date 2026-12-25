// Each change waits for the one before it, so the last click decides the
// video's state, even if it was made before the page finished loading.
let saving = new Promise((resolve) => {
	document.addEventListener("DOMContentLoaded", resolve);
}).then(markOpenedVideo);

document.addEventListener("submit", (event) => {
	const button = event.submitter;
	if (!button?.closest("[data-video]")) return;

	event.preventDefault();
	saving = saving.then(() => mark(button));
});

// Browsers can go back to a page as it was left, without asking the server.
window.addEventListener("pageshow", (event) => {
	if (!event.persisted && navigationType() !== "back_forward") return;

	// Reloading would clear an address typed into the form.
	if (document.querySelector(".add")) fetch("/").then((response) => response.text()).then(showCounts).catch(() => {});
	else location.reload();
});

function navigationType() {
	return performance.getEntriesByType("navigation")[0].type;
}

async function markOpenedVideo() {
	const button = document.querySelector("article .mark-seen");
	if (button && navigationType() === "navigate") await mark(button);
}

async function mark(button) {
	const video = button.closest("[data-video]");
	const error = document.querySelector(".toast");
	error.textContent = "";

	const html = await fetch(button.formAction, {method: "POST"})
		.then((response) => response.ok ? response.text() : null)
		.catch(() => null);
	if (html === null) {
		error.textContent = "Couldn’t update the video. Try again.";
		return;
	}

	const focused = button === document.activeElement;
	const seen = button.matches(".mark-seen");
	video.toggleAttribute("data-seen", seen);
	if (focused) video.querySelector(seen ? ".mark-unseen" : ".mark-seen").focus({preventScroll: true});
	showCounts(html);
}

function showCounts(html) {
	const counts = document.querySelectorAll("nav small");
	new DOMParser().parseFromString(html, "text/html").querySelectorAll("nav small").forEach((count, i) => {
		counts[i].textContent = count.textContent;
	});
}
