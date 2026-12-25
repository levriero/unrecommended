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
	if (document.querySelector(".add")) load(location.href, {cache: "no-cache"}).then(showChannels).catch(() => {});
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

	const page = await load(button.formAction, {method: "POST"}).catch(() => null);
	if (!page) {
		error.textContent = "Couldn’t update the video. Try again.";
		return;
	}

	const focused = button === document.activeElement;
	const seen = button.matches(".mark-seen");
	video.toggleAttribute("data-seen", seen);
	if (focused) video.querySelector(seen ? ".mark-unseen" : ".mark-seen").focus({preventScroll: true});
	showCounts(page);
}

async function load(url, options) {
	const response = await fetch(url, options);
	if (!response.ok) throw new Error(response.statusText);
	return new DOMParser().parseFromString(await response.text(), "text/html");
}

function showCounts(page) {
	const counts = document.querySelectorAll("nav small");
	page.querySelectorAll("nav small").forEach((count, i) => {
		counts[i].textContent = count.textContent;
	});
}

function showChannels(page) {
	showCounts(page);
	const focused = document.activeElement.closest(".channels a")?.getAttribute("href");
	document.querySelector(".channels").replaceWith(page.querySelector(".channels"));
	if (focused) document.querySelector(`.channels a[href="${focused}"]`)?.focus({preventScroll: true});
}
