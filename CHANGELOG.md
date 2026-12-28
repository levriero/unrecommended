# Changelog

## Unreleased

- Before upgrading, stop the app and back up the database. The app upgrades it on first start, after which earlier versions can't open it.
- The app now needs a password. The first time you start this version, find the setup code in the app's log, then open the app to choose a password of at least 15 characters. Devices stay signed in for 90 days after you last use the app on them.
- To use the app from another device, you now need HTTPS. Before upgrading, put a reverse proxy with HTTPS in front of it. `http://localhost` still works on the computer that runs the app.
- If you forget the password, `unrecommended -reset-password` signs out every device and prints a new setup code.
- `-dev` is gone. To reuse its port and database, set `UNRECOMMENDED_ADDR=:8081` and `UNRECOMMENDED_DB=unrecommended-dev.db`. Only the three newest videos in a new channel start unseen.
- On Subscribed, Followed, History and channel pages, Previous page replaces First page so you can go back one page at a time.

## v0.10.0

- Before upgrading, check `UNRECOMMENDED_ALLOWED_HOSTS`. Schemes, ports, paths and wildcards now prevent startup.
- A missing YouTube video no longer stops the app fetching lengths for older videos.
- An old tab can no longer move a removed channel or postpone deletion by removing it again.
- With JavaScript enabled, the app warns you if saving a change redirects you outside the app, for example to a sign-in page.
- The health check now uses `/healthz`.
- Other sites can't show the app in a frame.

## v0.9.0

- Moving or removing a channel shows a message with an Undo button. Remove no longer asks you to confirm.
- A removed channel disappears at once, but its videos and history aren't deleted for at least 48 hours, so that Undo can bring them back. If you add the channel again instead, it starts from scratch.
- Moving or removing a channel on the Channels page doesn't reload it, if JavaScript is on.
- The database is upgraded the first time this version starts, and earlier versions can't open it afterwards. To be able to go back, stop the app and copy its database before you upgrade.

## v0.8.0

- The Channels page shows channels as tiles, grouped into Subscribed and Followed. Each tile shows how many videos are unseen and whether the channel has stopped updating.
- Moving and removing a channel are in the menu on its tile, and on the channel's own page.
- The top of the Channels page shows when channels were last checked and how many aren't updating. The error itself is on the channel's page.

## v0.7.0

- The Watch page lists up to seven of the channel's latest videos, beside a smaller player on wide windows and below the player on others. The channel's name links to its page.
- Channel names and titles that are one long word no longer make a page scroll sideways on a phone.

## v0.6.0

- The app has a new look, with its own font, Roboto. The menu stays at the top while you scroll, and lists have one to four columns depending on the width of the window.
- Mark seen and Mark unseen are icons on video cards. The icon is filled in once you've seen the video.
- Dates between 14 and 60 days old are shown in weeks. Hover over a date to see it in full.

## v0.5.0

- Subscribed and followed videos have separate pages, with 24 videos per page. The menu shows how many unseen videos each has.
- Recently seen is now History, and keeps every video you watch or mark as seen instead of deleting it after 48 hours, so the database grows over time. Its address is `/history` instead of `/seen`.
- A channel's page also shows 24 videos at a time.

## v0.4.0

- Videos from followed channels stay on the home page until you've seen them, instead of disappearing 15 days after they were published.
- Adding a followed channel shows its three newest videos, however old they are.
- Every video has a button to mark it seen or unseen. With JavaScript on, the page doesn't reload, and a video you mark seen on the home page is dimmed, then gone the next time you load the page.
- Videos are ordinary links, so you can open them in a new tab. Opening one marks it as seen if JavaScript is on.
- Seen videos no longer reappear when you go back to a page.
- The database is upgraded the first time this version starts, and earlier versions can't open it afterwards. The upgrade marks followed videos older than 15 days as seen, so they don't all come back at once. To be able to go back, stop the app and copy its database before you upgrade.

## v0.2.0

- Videos show their length and their channel's picture. The picture is on the channel's page too.
- The database is upgraded the first time this version starts, and earlier versions can't open it afterwards. To be able to go back, stop the app and copy its database before you upgrade.

## v0.1.3

- Older videos no longer appear as new when a channel deletes or hides a recent one.
- Build with Go 1.27.5, which fixes security vulnerabilities in Go's standard library.

## v0.1.2

- Publish releases as `ghcr.io/levriero/unrecommended:<version>`.

## v0.1.1

- Marking a video as seen updates its card in place instead of reloading the page. The button still works without JavaScript.

## v0.1.0

First release.

- Follow YouTube channels by URL or handle, without a Google account.
- The home page lists new videos from the channels you follow, with no recommendations.
- Put channels in tiers, dismiss videos, mark them unseen again, and find them on the Recently seen page.
- Each channel has its own page.
- Channels are checked for new videos when the app starts and every 30 minutes after that, and old videos are cleaned up.
- Runs in Docker with the included Dockerfile and Compose file, with a health check.
