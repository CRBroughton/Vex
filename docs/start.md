# Your first Vex computer

This installs NixOS with Vex on one computer. You need no NixOS knowledge,
no GitHub account and no second computer.

You turn on **modules** (a desktop, gaming, a browser), and Vex builds a
system to match. If a change goes wrong, the previous system is still in the
boot menu.

You need a USB stick, an internet connection, and a computer with at least
4 GB of memory.

> **This erases the computer's disk.** Back up your files first.

## 1. Start from the USB stick

Write the [NixOS minimal ISO](https://nixos.org/download) to the stick and
start the computer from it. If it won't start, turn off Secure Boot in the
computer's firmware settings. You get a text prompt.

On Wi-Fi, run `nmtui` and choose **Activate a connection**. With a cable,
there is nothing to do.

## 2. Install

```bash
sudo nix --extra-experimental-features "nix-command flakes" run github:CRBroughton/vex -- install
```

Vex takes a few minutes to download, then asks for:

- a name for the computer, such as `laptop`;
- your user name, keyboard and password;
- your time zone, such as `Europe/London`;
- a desktop: **plasma** (closest to Windows), **gnome** (a little like macOS)
  or **niri** (tiling windows, mostly from the keyboard);
- what else you want: a browser, printing, gaming and so on. Press `space` to
  tick and `enter` to go on; you can change all of it later;
- the disk to install to.

Nothing is erased until you type the computer's name to confirm. The
configuration is also checked before the disk is touched.

When it says the computer is ready, run `reboot` and take the stick out. Wi-Fi
networks you joined in the installer come along.

## 3. Turn things on

Log in, open a terminal, and go to your configuration:

```bash
cd ~/vex
vex ls -a        # everything you can turn on
vex add gaming   # Steam, and what games need (if you didn't tick it)
vex apply        # build it, show what changes, switch to it
```

`vex apply` asks for your password. The new apps are then in your app menu.

Modules have options:

```bash
vex inspect gaming                 # what they are
vex set gaming.remotePlay true
vex set desktop.environment gnome  # another desktop; restart after vex apply
vex apply
```

Your name on git commits starts as your user name. To change it:

```bash
vex set git.userName "Ada Lovelace"
vex set git.userEmail ada@example.com
vex apply
```

## 4. Change your mind

```bash
vex rm gaming
vex apply
```

Games you downloaded stay in your home folder.

If the computer doesn't start properly after a change, restart it and pick an
older entry in the boot menu.

## 5. Update

```bash
cd ~/vex
nix flake update
vex apply
```

## Good to know

- **`~/vex` is your whole setup.** Keep a copy somewhere else. It holds no
  passwords.
- **For what no module covers,** edit `hosts/<name>/extra.nix`. Vex never
  changes that file after the install. NVIDIA graphics drivers go there.
- **Several computers?** See [Running a fleet with Vex](fleet.md).
