# ModAVDRemote

[简体中文](README.md) | **English**

The remote access module of [ModAVD](https://github.com/ModAVD/ModAVD): view the instances on your computer in your phone's browser when the two are not in the same network.

ModAVD itself only supports phones in the same LAN. This module is not released with it. **There is only source code here, and no built files**: those who need it build it and import it in the manager.

- 64-bit (x64) Windows only, with a ModAVD manager that can import a remote access module.
- Phones connected through the module **can only view**. They cannot tap, type, start or shut down.
- The network part is the open source library of [Tailscale](https://github.com/tailscale/tailscale). You need a Tailscale account of your own.

## Two ways

| | Private network (default) | Internet (off until you turn it on) |
|---|---|---|
| Who can open the pairing page | Only devices signed in to your own account | Anyone |
| What the phone needs | The Tailscale app, signed in to the same account | Nothing |
| Address | `http://100.x.y.z:20080` | `https://<name>.<your network>.ts.net` |
| Settings on Tailscale's website | None | Yes, see below |

If you are not sure, use the private network.

Mainland China: Tailscale has no relay servers there. Whether it connects, and how fast, depends on the carrier. Its official app is not in the App Store of mainland China.

## Build

1. Install [Go](https://go.dev/dl/) 1.27.4 or later, and Git.
2. Run in PowerShell:

   ```powershell
   git clone https://github.com/ModAVD/ModAVDRemote.git
   cd ModAVDRemote
   .\build.ps1
   ```

   The first time it downloads the dependencies, which takes some minutes. The result is `out\modavd-remote.exe`, about 23 MB.

Only use a file you have built yourself, never one somebody gives you: it runs with the rights of your Windows user.

## Set up and import

1. Sign in once. It shows an address; open it in a browser and sign in:

   ```powershell
   .\out\modavd-remote.exe login
   ```

   The computer is called `modavd` in your Tailscale network. For another name add `--name <name>` (small letters, digits and `-`).

2. In the manager open Components, click Choose files… in the row Remote access module, and choose `out\modavd-remote.exe`.
3. Open Phone access and turn on Use the remote access module.
4. On the phone open the Tailscale app, sign in to the same account and connect.
5. In Phone access choose Private network under Network, and scan the QR code with the phone.
6. The computer and the phone show the same two digits. Compare them and click Allow viewing on the computer.

Keep `out\modavd-remote.exe`: it is what changes the settings and signs out later. After building again, import it again.

## Access from the internet

With this on, anyone on the internet can open the pairing page (without pairing they see no instances). Turn it on only when you need it.

1. On Tailscale's website turn on MagicDNS and HTTPS certificates on the DNS page, and allow Funnel in Access controls:

   ```json
   "nodeAttrs": [{ "target": ["autogroup:member"], "attr": ["funnel"] }]
   ```

2. Turn off Use the remote access module in the manager, then run:

   ```powershell
   .\out\modavd-remote.exe public on
   ```

3. Turn on Use the remote access module again, then Allow connections from the internet. The first time a certificate has to be issued, which may take some minutes.

The name of the device and of your network will be in the public log of certificates, which is why the default name says nothing about the computer. Tailscale limits the bandwidth of this traffic and does not say to how much. After 7 days without a phone from the internet the manager turns this off. When you no longer need it, run `public off`.

## What it does and does not do

- The manager starts it, and it ends when Phone access is turned off or the manager exits. It installs no driver or service, needs no administrator rights and does not start with Windows.
- Its only connection to the manager is the pipes it is given at the start, through which it hands on the requests of the phones. Who may connect and see what is decided by the manager alone.
- It opens no TCP port on the network cards of the computer. Tailscale's library uses a UDP port to reach your other devices directly; what goes there is encrypted. Windows Firewall may ask about it. It usually works without that too, perhaps through a relay.
- It does not ask the router to open ports and does not send logs to Tailscale.
- In the private network it only takes devices of your own account. Other members of the network and devices shared with you are refused.
- The encryption of access from the internet ends on your computer: the relays cannot see what is sent.
- The sign-in and the keys are in `%LOCALAPPDATA%\ModAVDRemote`. They are not encrypted by themselves: a program that can read the files of your Windows user can read them.

## No longer needed

1. Remove the remote access module in Components in the manager. The phones paired through it are removed with it.
2. Leave the network and delete the keys on this computer:

   ```powershell
   .\out\modavd-remote.exe logout
   ```

## Problems

| The manager says | What to do |
|---|---|
| The module is not set up yet | Run `login`, then turn it on again |
| The module has been signed out | Turn the module off in the manager and run `login` again |
| The module has no connection | Check that the computer is online and can open Tailscale's website |
| Access from the internet cannot be opened | Check the settings on Tailscale's website described above; the module tries again every minute |
| The module is already running elsewhere | One Windows user can run one copy only: close the other one |
| This module has interface version … | Update the source (`git pull`), build and import again |

For anything else use the [issues of ModAVD](https://github.com/ModAVD/ModAVD/issues).

## Development

What is agreed with the manager is at the top of [`internal/manager/manager.go`](internal/manager/manager.go); the manager's side is in `internal/ui/API.en.md` of ModAVDManager. The tests run a Tailscale network of their own on this computer and need no account:

```powershell
go vet ./...
go test ./...
```

## License

[AGPL-3.0-or-later](LICENSE). For the code of others see [NOTICE](NOTICE).
