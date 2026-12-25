// Each change waits for the one before it, so the last click decides the
// result, even if it was made before the page finished loading.
let saving = new Promise((resolve) => {
	document.addEventListener("DOMContentLoaded", resolve);
}).then(markOpenedVideo);

document.addEventListener("submit", (event) => {
	const button = event.submitter;

	let change;
	if (button?.closest("[data-video]")) change = mark;
	else if (button?.matches("[formaction]") && document.querySelector(".channels")) change = changeChannel;
	else return;

	event.preventDefault();
	saving = saving.then(() => change(button));
});

// Browsers can go back to a page as it was left, without asking the server.
window.addEventListener("pageshow", (event) => {
	if (!event.persisted && navigationType() !== "back_forward") return;

	// Reloading would clear an address typed into the form.
	if (document.querySelector(".add")) load(location.href, {cache: "no-cache"}).then(({page}) => showChannels(page)).catch(() => {});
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
	const saved = await save(button);
	if (!saved) return;

	const video = button.closest("[data-video]");
	const focused = button === document.activeElement;
	const seen = button.matches(".mark-seen");
	video.toggleAttribute("data-seen", seen);
	if (focused) video.querySelector(seen ? ".mark-unseen" : ".mark-seen").focus({preventScroll: true});
	showCounts(saved.page);
}

async function changeChannel(button) {
	const saved = await save(button);
	if (!saved) return;

	history.replaceState(null, "", saved.url);
	showChannels(saved.page);
	document.querySelector(".toast[role='status']")?.focus({preventScroll: true});
}

async function save(button) {
	const error = document.querySelector(".toast[role='alert']");
	error.textContent = "";

	const body = new URLSearchParams(new FormData(button.form, button));
	return load(button.formAction, {method: "POST", body}).catch(() => {
		error.textContent = "Couldn’t save the change. Try again.";
	});
}

async function load(url, options) {
	const response = await fetch(url, options);
	if (!response.ok) throw new Error(response.statusText);
	const page = new DOMParser().parseFromString(await response.text(), "text/html");
	if (!page.querySelector("nav small")) throw new Error(`Unexpected page at ${response.url}`);
	return {url: response.url, page};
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
	for (const part of [".channels", ".toasts"]) document.querySelector(part).replaceWith(page.querySelector(part));
	if (focused) document.querySelector(`.channels a[href="${focused}"]`)?.focus({preventScroll: true});
}
