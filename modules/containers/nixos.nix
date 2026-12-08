{ config, lib, ... }:

let
  cfg = config.vex.containers;
in
{
  options.vex.containers = {
    enable = lib.mkEnableOption "containers: Podman or Docker";

    engine = lib.mkOption {
      type = lib.types.enum [
        "podman"
        "docker"
      ];
      default = "podman";
      description = ''
        "podman" (no daemon, rootless; a `docker` command that runs podman) or
        "docker" (the Docker daemon).
      '';
    };

    users = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      description = ''
        With Docker: who may use it (the docker group, which is as good as
        root). Podman needs no group.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    virtualisation.podman = lib.mkIf (cfg.engine == "podman") {
      enable = true;
      dockerCompat = true;
      defaultNetwork.settings.dns_enabled = true;
      autoPrune.enable = true;
    };
    virtualisation.docker = lib.mkIf (cfg.engine == "docker") {
      enable = true;
      autoPrune.enable = true;
    };
    users.groups.docker = lib.mkIf (cfg.engine == "docker") { members = cfg.users; };
  };
}
