# A Raspberry Pi 4, booted from an SD card (or USB drive) with U-Boot and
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
      type = lib.types.enum [ "4" ];
      default = "4";
      description = "Which Raspberry Pi: 4 (the Pi 4 Model B, Pi 400 and Compute Module 4).";
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = pkgs.stdenv.hostPlatform.isAarch64;
        message = "vex.raspberry-pi: the machine's system must be aarch64-linux (vex.json \"system\").";
      }
    ];

    boot.loader.grub.enable = false;
    boot.loader.generic-extlinux-compatible.enable = true;
    boot.consoleLogLevel = lib.mkDefault 7;
    # Serial (GPIO 14/15) and the screen.
    boot.kernelParams = [
      "console=ttyS1,115200n8"
      "console=tty0"
    ];

    sdImage = {
      # The image is compressed after vex puts the host key in it.
      compressImage = false;
      populateFirmwareCommands =
        let
          configTxt = pkgs.writeText "config.txt" ''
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
