# VM test for vex.calendar: Radicale signs people in from a bcrypt htpasswd
# file, keeps each person to their own calendars, and stores an event a
# CalDAV client (GNOME Calendar, DAVx5) puts there.
#
#   nix build .#checks.x86_64-linux.calendar -L
{ pkgs, self }:

pkgs.testers.runNixOSTest {
  name = "vex-calendar";
  node.pkgsReadOnly = false;

  nodes.pi = {
    imports = [
      "${self}/modules/core/contrib.nix"
      "${self}/modules/calendar/nixos.nix"
    ];
    vex.calendar = {
      enable = true;
      usersFile = "/var/lib/calendar-users";
      open = "everywhere";
    };
    environment.systemPackages = [ pkgs.apacheHttpd ];
  };
  nodes.laptop = { };

  testScript = ''
    pi.wait_for_unit("multi-user.target")
    # What an agenix secret would hold: a bcrypt line per person.
    pi.succeed(
        "htpasswd -nbB craig hunter2 > /var/lib/calendar-users"
        " && htpasswd -nbB zoe sesame >> /var/lib/calendar-users"
        " && chown radicale /var/lib/calendar-users && chmod 400 /var/lib/calendar-users"
        " && systemctl restart radicale"
    )
    pi.wait_for_open_port(5232)
    laptop.wait_for_unit("multi-user.target")

    url = "http://pi:5232/craig/personal/"
    curl = "curl -sf -o /dev/null -w '%{http_code}' "

    with subtest("a wrong password is refused"):
        code = laptop.succeed("curl -s -o /dev/null -w '%{http_code}' -u craig:nope -X PROPFIND http://pi:5232/craig/").strip()
        assert code == "401", code

    with subtest("a calendar is made and holds an event"):
        laptop.succeed(curl + "-u craig:hunter2 -X MKCALENDAR " + url)
        event = "\r\n".join([
            "BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//vex//test//EN",
            "BEGIN:VEVENT", "UID:dentist@vex", "DTSTAMP:20261213T090000Z",
            "DTSTART:20261215T100000Z", "DTEND:20261215T110000Z", "SUMMARY:Dentist",
            "END:VEVENT", "END:VCALENDAR", ""])
        laptop.succeed("cat > /tmp/event.ics <<'ICS'\n" + event + "ICS")
        laptop.succeed(curl + "-u craig:hunter2 -X PUT -H 'Content-Type: text/calendar' --data-binary @/tmp/event.ics " + url + "dentist.ics")
        got = laptop.succeed("curl -sf -u craig:hunter2 " + url + "dentist.ics")
        assert "SUMMARY:Dentist" in got, got

    with subtest("others cannot read it"):
        code = laptop.succeed("curl -s -o /dev/null -w '%{http_code}' -u zoe:sesame " + url + "dentist.ics").strip()
        assert code in ("403", "404"), code

    with subtest("the calendar survives a restart, on disk"):
        pi.succeed("systemctl restart radicale")
        pi.wait_for_open_port(5232)
        laptop.succeed("curl -sf -u craig:hunter2 " + url + "dentist.ics | grep -q Dentist")
        pi.succeed("test -d /var/lib/radicale/collections/collection-root/craig/personal")
  '';
}
