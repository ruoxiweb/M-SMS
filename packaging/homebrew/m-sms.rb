cask "m-sms" do
  arch arm: "arm64", intel: "x86_64"

  version "0.3.0"
  sha256 :no_check

  url "https://github.com/ruoxiweb/M-SMS/releases/download/v#{version}/M-SMS-v#{version}-darwin-#{arch}.dmg"
  name "M-SMS"
  desc "Multi-SIM 4G SMS & Software Wi-Fi Calling (VoWiFi) Gateway for macOS"
  homepage "https://github.com/ruoxiweb/M-SMS"

  app "M-SMS.app"

  postflight do
    system_command "/usr/bin/xattr",
                   args: ["-cr", "#{appdir}/M-SMS.app"],
                   sudo: false
  end

  zap trash: [
    "~/Library/Application Support/M-SMS",
    "~/Library/LaunchAgents/com.msms.desktop.plist",
  ]
end
