# Couch TV on pi4

`couch-tv-bridge.service` on pi4 runs [Seagey/couch-tv](https://github.com/Seagey/couch-tv)
v0.13.19 (commit `d6d5b3b`) for the LG TV at `192.168.50.102`. The entry point is
`bridge/server.py`, which loads `bridge/lg.py`. Upstream reference:
[docs/LG.md](https://github.com/Seagey/couch-tv/blob/v0.13.19/docs/LG.md).

- Module: `modules/pi4-couch-tv.nix`. Package: `packages/couch-tv.nix`.
- State: `/var/lib/couch-tv` (user `couch-tv`, mode 0700).
- LG tools: nixpkgs `ares-cli` (3.2.3).
- Test: `nix eval --impure --json --file tests/pi4-couch-tv.nix`
  It reads Git-tracked files only, so `git add` new files first.
- The test runs without secrets. A full `pi4` build or deploy needs the encrypted,
  Git-tracked HolyArrs key: see [pi4-holyarrs-tv-proxy.md](pi4-holyarrs-tv-proxy.md).

Deployed to pi4 and installed on the TV on 28 November 2026. The pairing key,
bridge connection, app installation and manual Developer Mode renewal were
verified. New files still need to be tracked by Git for future Git-flake builds.

Give both devices fixed DHCP reservations in the router: the TV is
`192.168.50.102`, and the Pi is currently `192.168.50.238`. The Pi's address is
built into the TV app; if it changes, rebuild and reinstall the `.ipk`.

## 1. On the TV

1. Install **Developer Mode** from the LG Content Store.
2. Sign in with an LG developer account.
3. Switch **Dev Mode Status** on. The TV restarts.
4. Open Developer Mode again. Switch **Key Server** on.
5. Leave that app open until step 2 below finishes. Note the 6-character passphrase.

## 2. Pair the LG tools (on the Pi, `ssh kyle@pi4.local`)

```sh
couch-tv-run ares-setup-device -a lounge -i username=prisoner -i host=192.168.50.102 -i port=9922
couch-tv-run ares-novacom --device lounge --getkey
```

Type the passphrase **only at the prompt**. Do not put it in a command argument,
a file in this repo, or a Nix option: arguments appear in shell history and `ps`.

Check it (Developer Mode opens on the TV):

```sh
couch-tv-run ares-launch --device lounge com.palmdts.devmode
```

If this fails with "All configured authentication methods failed", do not put the
passphrase in an `ares-setup-device` command: it would be exposed in the process
list. Remove and recreate the device entry, make sure **Key Server** is still on,
then repeat `ares-novacom --getkey` and enter the current passphrase at its prompt.
The passphrase changes when Developer Mode is switched on again.

## 3. Build and install the app

The v0.13.19 release ships **no `.ipk`**. It is built from the pinned source.

Use the Pi's reserved numeric address:

```sh
couch-tv-build-ipk --bridge http://192.168.50.238:5400
couch-tv-run ares-install --device lounge ipk/app.couchtv.home_1.0.0_all.ipk
couch-tv-run ares-launch --device lounge app.couchtv.home
```

The `.ipk` **contains the bridge pairing key**. It stays in
`/var/lib/couch-tv/ipk/`; do not share or commit it.

## 4. Accept the remote (at the TV, once)

```sh
sudo systemctl restart couch-tv-bridge
```

On the TV, move the highlight to **Accept**, then press OK, within two minutes.
If no prompt appears, enable **LG Connect Apps** in the TV network settings and
restart the service again.

Then switch the TV off and on. Couch TV should open within a few seconds.

## Home button redirect

The native no-root helper does not stay running on this TV, so it is not used.
Instead, the Pi bridge watches the foreground app. Pressing the Magic Remote's
Home button briefly shows LG Home, then the bridge reopens Couch TV. This is not
a true replacement of LG Home and normally has a short visible delay. To stay on
LG Home, press **Home again within three seconds** after Couch TV reopens.

## Credentials

All paths are under `/var/lib/couch-tv`. They survive reboots and rebuilds.
Reflashing the card removes them.

| File | Contents | Created by |
|---|---|---|
| `bridge.key` | Bridge API key | Service, first start |
| `data/lg-lounge-key.txt` | TV client key | Bridge, after Accept |
| `.ssh/lounge_webos` | Developer Mode SSH key | `ares-novacom --getkey` |
| `.webos/tv/novacom-devices.json` | Device entry, **including the passphrase** | `ares-setup-device`, `--getkey` |

Back up this directory only to an encrypted location.

## Developer Mode renewal

The bridge runs this once a day while the TV is on:

```sh
couch-tv-run ares-launch --device lounge com.palmdts.devmode -p '{"extend":true}'
```

Check the result:

```sh
sudo sh -c 'printf "Authorization: Bearer %s" "$(cat /var/lib/couch-tv/bridge.key)" | curl -s -H @- http://127.0.0.1:5400/api/tvs'
```

Look at `devmode`. If the session expires, LG removes the app: repeat steps 1 to 3.

## Network and limits

- TCP 5400 is open only on the Pi's Wi-Fi and Ethernet interfaces. Traffic is
  plain HTTP; every protected API call needs the key. Do not forward this port
  to the internet.
- Phone remote web UI is **not built** (upstream needs `npm run build` in `remote/`).
- No TV MAC address is configured, so Wake-on-LAN from fully off does not work.
  Add `mac` to the TV entry in the module.
- Weather is configured for ZIP code 98662 (`Vancouver, WA`).
- `config.json` is generated by Nix and read-only. Change settings in the module.

## Updating

Change `version`, `rev` and `hash` in `packages/couch-tv.nix`, deploy, then
repeat step 3.
