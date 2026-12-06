# agenix: who can decrypt each secret. Add each machine's host key once it's
# installed:  ssh-keyscan -t ed25519 <host>   (then `just rekey`).
let
  me = "ssh-ed25519 AAAA... me@laptop";

  server = "ssh-ed25519 AAAA... root@server";
  desktop = "ssh-ed25519 AAAA... root@desktop";
  all = [
    server
    desktop
  ];
in
{
  "cache-key.age".publicKeys = [
    me
    server
  ];
  "tailscale-key.age".publicKeys = [ me ] ++ all;
}
