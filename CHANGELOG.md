# Changelog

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
