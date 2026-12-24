# Telegram bot on protocol v3

The official [mikan](https://github.com/Miroshka000/mikan) bot, `getmikan/telegram`: the menu, the
subscription and its devices, the shop, the balance and the notices. It lives on the public addon
API and the panel's proxy of the Bot API, as anybody's bot could, and has neither settings nor
data of its own. The bot of protocol v2 is in [`tools/telegram`](../../../tools/telegram).

The code is not here: the image is `cmd/mikan-telegram` of mikan at the commit
[`source.json`](source.json) names.

- That commit is of mikan's dev or main, and its check `telegrambot`, which draws every screen
  against the panel itself, is green. `catalog check` asks GitHub about both. The check runs on a
  push to dev that touches the bot; for another commit start the workflow by hand while it is the
  tip of dev.
- [`mikan.addon.json`](mikan.addon.json) is `cmd/mikan-telegram/mikan.addon.json` of that commit
  with zeros for `publisher.key`. The build of the image compares the two.
- Its permissions are no more than the ceiling in `spec/official/telegram.json`: a panel installs
  the bot with that grant and asks nobody.

## A new version

1. Raise `version` in `cmd/mikan-telegram/mikan.addon.json` of mikan and wait for `telegrambot` on
   the commit in dev. The image says the version it finds there, so a new base image of the
   Dockerfile here waits for a new version of the bot as well.
2. Copy that manifest here with the key of zeros, and put the commit and the version into
   `source.json`.

```sh
cd addons
go run ./cmd/catalog check
docker buildx build --platform linux/amd64 -f tools/telegram/Dockerfile -t telegram --load .
docker run --rm --network none --read-only telegram --mikan-self-check
```
