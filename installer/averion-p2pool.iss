; Inno Setup script for Averion P2Pool (Windows).
; Built by .github/workflows/release.yml:  iscc /DAppVersion=x.y.z installer\averion-p2pool.iss

#ifndef AppVersion
  #define AppVersion "0.0.0-dev"
#endif
#ifndef NumVersion
  #define NumVersion "0.0.0.0"
#endif

[Setup]
AppId={{8E5B2C1A-6B7F-4F0E-9C2D-A1E0B7C3D4F5}
AppName=Averion P2Pool
AppVersion={#AppVersion}
AppPublisher=mday440
AppPublisherURL=https://github.com/mday440/averion-p2pool
DefaultDirName={autopf}\Averion P2Pool
DefaultGroupName=Averion P2Pool
DisableProgramGroupPage=yes
LicenseFile=..\LICENSE
; Shown before installing (SignPath: privacy policy shown during installation)
InfoBeforeFile=..\PRIVACY.md
VersionInfoProductName=Averion P2Pool
VersionInfoProductVersion={#NumVersion}
VersionInfoProductTextVersion={#AppVersion}
VersionInfoVersion={#NumVersion}
VersionInfoDescription=Averion P2Pool installer
VersionInfoCopyright=MIT License, mday440
OutputDir=..\dist
OutputBaseFilename=AverionP2Pool-Setup-{#AppVersion}
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
PrivilegesRequired=admin
UninstallDisplayIcon={app}\averion-p2pool.ico
SetupIconFile=..\assets\icon.ico

[Types]
Name: "host";   Description: "Host: this computer runs the node and P2Pool (one per fleet)"
Name: "worker"; Description: "Worker: this computer mines into a host"

[Components]
Name: "host";   Description: "Host mode";   Types: host;   Flags: exclusive
Name: "worker"; Description: "Worker mode"; Types: worker; Flags: exclusive

[Tasks]
Name: "firewall"; Description: "Allow workers on my private network to connect (Windows Firewall, private networks only)"; Components: host
Name: "startup";  Description: "Start when I sign in to Windows"

[Files]
Source: "..\dist\windows-amd64\averion-p2pool.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\assets\icon.ico"; DestDir: "{app}"; DestName: "averion-p2pool.ico"
Source: "..\LICENSE"; DestDir: "{app}"; DestName: "LICENSE.txt"
Source: "..\THIRD_PARTY_NOTICES.md"; DestDir: "{app}"; DestName: "THIRD_PARTY_NOTICES.txt"

[Icons]
Name: "{group}\Averion P2Pool Host";   Filename: "{app}\averion-p2pool.exe"; IconFilename: "{app}\averion-p2pool.ico"; Parameters: "host"
Name: "{group}\Averion P2Pool Worker"; Filename: "{app}\averion-p2pool.exe"; IconFilename: "{app}\averion-p2pool.ico"; Parameters: "worker"
Name: "{group}\Uninstall Averion P2Pool"; Filename: "{uninstallexe}"
Name: "{autodesktop}\Averion P2Pool"; Filename: "{app}\averion-p2pool.exe"; IconFilename: "{app}\averion-p2pool.ico"; Parameters: "{code:ModeArg}"
Name: "{userstartup}\Averion P2Pool"; Filename: "{app}\averion-p2pool.exe"; IconFilename: "{app}\averion-p2pool.ico"; Parameters: "{code:ModeArg} --autostart --no-browser"; Flags: runminimized; Tasks: startup

[Run]
; Remove any rules from an earlier install first, so reinstalling doesn't add duplicates.
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""Averion P2Pool fleet"""; Flags: runhidden; Tasks: firewall
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""Averion P2Pool stratum"""; Flags: runhidden; Tasks: firewall
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""Averion P2Pool discovery"""; Flags: runhidden; Tasks: firewall
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall add rule name=""Averion P2Pool fleet"" dir=in action=allow protocol=TCP localport=18991 profile=private"; Flags: runhidden; Tasks: firewall
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall add rule name=""Averion P2Pool stratum"" dir=in action=allow protocol=TCP localport=3333 profile=private"; Flags: runhidden; Tasks: firewall
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall add rule name=""Averion P2Pool discovery"" dir=in action=allow protocol=UDP localport=18994 profile=private"; Flags: runhidden; Tasks: firewall
Filename: "{app}\averion-p2pool.exe"; Parameters: "{code:ModeArg}"; Description: "Open Averion P2Pool now"; Flags: postinstall nowait skipifsilent

[UninstallRun]
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""Averion P2Pool fleet"""; Flags: runhidden; RunOnceId: "fwfleet"
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""Averion P2Pool stratum"""; Flags: runhidden; RunOnceId: "fwstratum"
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""Averion P2Pool discovery"""; Flags: runhidden; RunOnceId: "fwdiscovery"

[Code]
function ModeArg(Param: String): String;
begin
  if WizardIsComponentSelected('worker') then
    Result := 'worker'
  else
    Result := 'host';
end;
