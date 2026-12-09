# Secrets for a module

Secrets live encrypted in the fleet repo (`secrets/<name>.age`, with
[age](https://age-encryption.org)). `secrets/secrets.nix` says who can
open each: the admins (`secrets/admins.nix`, their SSH keys) and the
machines that need it (their `hosts/<name>/host-key.pub`). On the
machine, agenix puts it at `/run/agenix/<name>`, readable by root or the
owner given.

Work in a clone of the fleet repo, pulled fresh: the server commits to
it too.

1. **A rule in `secrets/secrets.nix`.** Prefer one that follows the
   module, so machines that turn it on later are included:

   ```nix
   "calendar-users.age".publicKeys = admins ++ keysWhere (name: modulesOf name ? calendar);
   ```

   The rule must hold *after* the change: if it follows the module,
   add the module to the machine's `vex.json` first (same commit).
   Check the recipients (admins plus the machines):

   ```bash
   nix eval --json --file secrets/secrets.nix '"<name>.age".publicKeys'
   ```

2. **The user writes the secret to a file**, with a command you give
   (see the module's guide). Never ask for its contents.

3. **Encrypt it, and check it opens** with the admin's key:

   ```bash
   r=$(mktemp)
   nix eval --json --file secrets/secrets.nix '"<name>.age".publicKeys' | jq -r '.[]' > "$r"
   nix shell nixpkgs#age -c sh -c "age -R $r -a -o secrets/<name>.age < ~/<file> &&
     age -d -i ~/.ssh/id_ed25519 secrets/<name>.age | cmp -s - ~/<file> && echo ok"
   rm -f "$r"
   ```

4. **Put it on the machine**, in `hosts/<machine>/extra.nix`:

   ```nix
   age.secrets.<name> = {
     file = ../../secrets/<name>.age;
     owner = "<service user>"; # leave out for root
   };
   ```

5. **Check the machine still evaluates**, then commit, push, and
   delete the plain file:

   ```bash
   git add -A
   nix eval --raw .#nixosConfigurations.<machine>.config.system.build.toplevel.drvPath
   git commit -m "✨ feat: <module> on <machine>" && git push
   rm -f ~/<file>
   ```

A new secret file must be `git add`ed before evaluating: flakes only
see tracked files.
