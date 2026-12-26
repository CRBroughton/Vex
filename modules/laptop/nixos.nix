{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.laptop;
in
{
  options.vex.laptop = {
    enable = lib.mkEnableOption "laptop power management: battery, lid, Bluetooth";

    power = lib.mkOption {
      type = lib.types.enum [
        "power-profiles"
        "tlp"
      ];
      default = "power-profiles";
      description = ''
        How to save battery: "power-profiles" (power-profiles-daemon: pick
        performance, balanced or power saver from the desktop) or "tlp"
        (TLP: tunes everything on battery by itself).
      '';
    };

    lid = lib.mkOption {
      type = lib.types.enum [
        "suspend"
        "hibernate"
        "lock"
        "ignore"
      ];
      default = "suspend";
      description = "What closing the lid does on battery (on power with a screen plugged in, nothing).";
    };

    bluetooth = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Whether to turn Bluetooth on.";
    };

    bluetoothOnBoot = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Whether Bluetooth powers up at boot, so headphones and mice
        reconnect by themselves. Off saves battery: turn it on from the
        desktop when you need it.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    services = {
      upower.enable = true;
      power-profiles-daemon.enable = cfg.power == "power-profiles";
      tlp.enable = cfg.power == "tlp";
      logind.settings.Login = {
        HandleLidSwitch = cfg.lid;
        HandleLidSwitchDocked = "ignore";
      };
    };
    hardware.bluetooth = {
      enable = cfg.bluetooth;
      powerOnBoot = cfg.bluetoothOnBoot;
    };
    environment.systemPackages = [ pkgs.brightnessctl ];
  };
}
