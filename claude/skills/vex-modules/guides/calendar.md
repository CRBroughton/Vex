# Calendar: your own calendars and contacts

The `calendar` module runs [Radicale](https://radicale.org), a small
CalDAV and CardDAV server: calendars and contacts on a machine of the
fleet, in place of Google Calendar or iCloud. Small enough for a
Raspberry Pi. GNOME Calendar, GNOME Contacts, Thunderbird, DAVx⁵ on
Android and iOS all speak it.

| Option | Default | |
|---|---|---|
| `usersFile` | — (required) | who may sign in: htpasswd lines, bcrypt |
| `port` | `5232` | calendars are at `http://<machine>:5232/` |
| `open` | `"tailnet"` | `"everywhere"` also opens it on the local network, but it is plain HTTP: passwords cross that network unencrypted. Keep `"tailnet"` unless the user has no Tailscale. |

## Ask first

- **Which machine?** One that is always on: a Pi, a home server. Not a
  laptop.
- **Who signs in?** One htpasswd line per person; each sees only their
  own calendars.

## Steps

1. **The password file** (the user runs it; it asks twice and writes
   only a bcrypt hash):

   ```bash
   nix shell nixpkgs#apacheHttpd -c sh -c 'htpasswd -nB <user> > ~/calendar-users'
   ```

   For more people: `htpasswd -nB <other> >> ~/calendar-users`.

2. **Secret and module, one commit** (see [secrets.md](secrets.md)):
   - `secrets/secrets.nix`:
     `"calendar-users.age".publicKeys = admins ++ keysWhere (name: modulesOf name ? calendar);`
   - `hosts/<machine>/vex.json`, under `modules`:
     `"calendar": { "usersFile": "/run/agenix/calendar-users" }`
   - `hosts/<machine>/extra.nix`:
     `age.secrets.calendar-users = { file = ../../secrets/calendar-users.age; owner = "radicale"; };`
   - encrypt `~/calendar-users`, check, commit, push, delete it.

3. **Wait for the deploy**, then check it answers, from a machine on
   the tailnet: `401` means it is up and asks for a password.

   ```bash
   curl -s -o /dev/null -w '%{http_code}\n' -X PROPFIND http://<machine>:5232/<user>/
   ssh root@<machine> systemctl is-active radicale
   ```

## On a machine outside a fleet

Same module, through `vex.json` (see "No fleet" in SKILL.md). Step 1 as
above; then:

1. Turn it on and build it, but check first:

   ```bash
   vex add calendar usersFile=/var/lib/radicale/users
   vex apply --dry          # tell the user what changes
   vex apply                # the user runs it: it asks for sudo
   ```

2. Put the password file in place, readable by radicale only, and
   restart it (the user runs it; the directory exists once the module is
   applied):

   ```bash
   sudo install -o radicale -g radicale -m 400 ~/calendar-users /var/lib/radicale/users
   sudo systemctl restart radicale
   rm ~/calendar-users
   ```

   If their flake already uses agenix or sops-nix, use a secret owned by
   `radicale` instead, and set `usersFile` to its path.

3. Check it as in step 3 above. Without Tailscale on the machine the
   default `open = "tailnet"` lets nothing in: ask whether to
   `vex set calendar open=everywhere`, and say that passwords then cross
   the local network unencrypted.

## On the user's devices

- **GNOME** (Calendar and Contacts): Settings → Online Accounts →
  *Calendar, Contacts and Files*: server `http://<machine>:5232/`, the
  user and password. Then in GNOME Calendar, Manage Calendars → Add
  Calendar, on that account.
- **Android:** DAVx⁵, "Login with URL and user name", same address.
- **iOS:** Settings → Calendar → Accounts → Add Account → Other →
  CalDAV.
- Phones need Tailscale on to reach it (with `open = "tailnet"`).

## Moving off Google Calendar

1. Google Calendar → Settings → Import & export → **Export**: a zip with
   one `.ics` per calendar.
2. Make a calendar on Radicale for each (GNOME Calendar: Manage
   Calendars → Add Calendar).
3. Open each `.ics` with GNOME Calendar (or its menu → Import) and pick
   the Radicale calendar.
4. Check a few events, then switch the phone over and stop using
   Google's.

## Back it up

The calendars are files in `/var/lib/radicale/collections`. Offer the
`backups` module with `paths = [ "/var/lib/radicale/collections" ]`.
It is restic, encrypted before it leaves the machine, to any of: SFTP,
B2, S3-compatible storage, or through rclone (Google Drive, Dropbox,
OneDrive: `repository = "rclone:<remote>:vex-backups/<machine>"` and an
`rcloneConfigFile` secret). The user makes the rclone config on their
computer:

```bash
nix shell nixpkgs#rclone -c rclone --config ~/rclone.conf config create gdrive drive scope=drive.file
nix shell nixpkgs#openssl -c sh -c 'openssl rand -base64 32 > ~/restic-password'
```

Both become secrets (`rclone-config`, `restic-password`; rules on
`modulesOf name ? backups`). After the deploy, run the first backup and
list it:

```bash
ssh root@<machine> 'systemctl start restic-backups-vex && systemctl is-failed restic-backups-vex'
```

`inactive` means it finished well.
