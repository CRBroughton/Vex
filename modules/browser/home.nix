{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.browser;
  desktopFile =
    {
      firefox = "firefox.desktop";
      chromium = "chromium-browser.desktop";
    }
    .${cfg.browser};
in
{
  options.vex.browser = {
    enable = lib.mkEnableOption "a web browser";

    browser = lib.mkOption {
      type = lib.types.enum [
        "firefox"
        "chromium"
      ];
      default = "firefox";
      description = "Which browser: \"firefox\" or \"chromium\".";
    };

    default = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Whether it opens web links (the default browser).";
    };
  };

  config = lib.mkIf cfg.enable {
    programs.firefox.enable = cfg.browser == "firefox";
    programs.chromium = lib.mkIf (cfg.browser == "chromium") {
      enable = true;
      package = pkgs.chromium;
    };

    xdg.mimeApps = lib.mkIf (cfg.default && pkgs.stdenv.hostPlatform.isLinux) {
      enable = true;
      defaultApplications = lib.genAttrs [
        "text/html"
        "x-scheme-handler/http"
        "x-scheme-handler/https"
        "x-scheme-handler/about"
        "x-scheme-handler/unknown"
      ] (_: desktopFile);
    };
    home.sessionVariables = lib.mkIf cfg.default { BROWSER = cfg.browser; };
  };
}
