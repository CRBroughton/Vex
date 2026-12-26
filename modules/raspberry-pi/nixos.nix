# A Raspberry Pi 3 or 4, booted from an SD card (or USB drive) with U-Boot and
# extlinux, as nixpkgs' sd-image-aarch64 does, without the installer
# profile. vex builds the card image: system.build.sdImage. The first boot
# grows the root partition to the whole card.
{
  config,
  lib,
  pkgs,
  modulesPath,
  ...
}:

let
  cfg = config.vex.raspberry-pi;
in
{
  imports = [ "${modulesPath}/installer/sd-card/sd-image.nix" ];

  options.vex.raspberry-pi = {
    enable = lib.mkEnableOption "a Raspberry Pi: its boot from an SD card, firmware, and the SD card image vex makes";

    board = lib.mkOption {
      type = lib.types.enum [
        "3"
        "4"
      ];
      default = "4";
      description = "Which Raspberry Pi: 3 (3 B, 3 B+, Zero 2 W) or 4 (4 B, 400, Compute Module 4). The card image boots either; the board says which this one is.";
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = pkgs.stdenv.hostPlatform.isAarch64;
        message = "vex.raspberry-pi: the machine's system must be aarch64-linux (vex.json \"system\").";
      }
    ];

    boot = {
      loader.grub.enable = false;
      loader.generic-extlinux-compatible.enable = true;
      consoleLogLevel = lib.mkDefault 7;
      # Serial (GPIO 14/15) and the screen.
      kernelParams = [
        "console=ttyS1,115200n8"
        "console=tty0"
      ];
    };

    # The root partition grows to fill the card once, on the first boot or
    # the first deploy after this. nixpkgs' own (expandOnBoot) reads the
    # partition number from lsblk's MAJ:MIN, which util-linux 2.42 pads
    # with spaces ("2  "): sfdisk refuses it and the card stays at 5 GB.
    systemd.services.vex-grow-root = {
      description = "Grow the root partition and file system to fill the card";
      wantedBy = [ "multi-user.target" ];
      after = [ "local-fs.target" ];
      unitConfig.ConditionPathExists = "!/var/lib/vex-grow-root/done";
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        StateDirectory = "vex-grow-root";
      };
      path = [
        pkgs.util-linux
        pkgs.parted
        pkgs.e2fsprogs
      ];
      script = ''
        root=$(findmnt -n -o SOURCE /)
        disk=$(lsblk -dnpo PKNAME "$root" | tr -d '[:space:]')
        part=$(lsblk -dnpo PARTN "$root" | tr -d '[:space:]')
        echo ",+," | sfdisk -N"$part" --no-reread "$disk"
        partprobe "$disk"
        resize2fs "$root"
        touch /var/lib/vex-grow-root/done
      '';
    };

    sdImage = {
      # The image is compressed after vex puts the host key in it.
      compressImage = false;
      expandOnBoot = false;
      populateFirmwareCommands =
        let
          # One card boots a Pi 3 or a Pi 4: the firmware reads its section.
          configTxt = pkgs.writeText "config.txt" ''
            [pi3]
            kernel=u-boot-rpi3.bin
            # Otherwise the serial output is garbled.
            core_freq=250

            [pi02]
            kernel=u-boot-rpi3.bin

            [pi4]
            kernel=u-boot-rpi4.bin
            enable_gic=1
            armstub=armstub8-gic.bin
            disable_overscan=1
            arm_boost=1

            [cm4]
            otg_mode=1

            [all]
            arm_64bit=1
            enable_uart=1
            avoid_warnings=1
          '';
          fw = "${pkgs.raspberrypifw}/share/raspberrypi/boot";
        in
        ''
          (cd ${fw} && cp bootcode.bin fixup*.dat start*.elf $NIX_BUILD_TOP/firmware/)
          cp ${configTxt} firmware/config.txt
          cp ${pkgs.ubootRaspberryPi3_64bit}/u-boot.bin firmware/u-boot-rpi3.bin
          cp ${fw}/bcm2710-rpi-3-b.dtb ${fw}/bcm2710-rpi-3-b-plus.dtb ${fw}/bcm2710-rpi-cm3.dtb ${fw}/bcm2710-rpi-zero-2-w.dtb firmware/
          cp ${pkgs.ubootRaspberryPi4_64bit}/u-boot.bin firmware/u-boot-rpi4.bin
          cp ${pkgs.raspberrypi-armstubs}/armstub8-gic.bin firmware/armstub8-gic.bin
          cp ${fw}/bcm2711-rpi-4-b.dtb ${fw}/bcm2711-rpi-400.dtb ${fw}/bcm2711-rpi-cm4.dtb ${fw}/bcm2711-rpi-cm4s.dtb firmware/
        '';
      populateRootCommands = ''
        mkdir -p ./files/boot
        ${config.boot.loader.generic-extlinux-compatible.populateCmd} -c ${config.system.build.toplevel} -d ./files/boot
      '';
    };
  };
}
