; Installer for one user, so it needs no administrator.
#ifndef Version
  #define Version "0.0.0"
#endif
[Setup]
AppId={{6C1E3C0B-6B63-4E0E-9A5D-3B0F5B7C2D41}
AppName=Driftdrop
AppVersion={#Version}
AppPublisher=Driftdrop
DefaultDirName={autopf}\Driftdrop
DisableProgramGroupPage=yes
DisableDirPage=yes
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
SetupIconFile=icon.ico
UninstallDisplayIcon={app}\Driftdrop.exe
OutputDir=..\dist
OutputBaseFilename=driftdrop-windows-setup
CloseApplications=force

[Files]
Source: "..\dist\driftdrop-windows-amd64.exe"; DestDir: "{app}"; DestName: "Driftdrop.exe"; Flags: ignoreversion

[Tasks]
Name: startup; Description: "Start Driftdrop with this computer"; Flags: unchecked

[Icons]
Name: "{autoprograms}\Driftdrop"; Filename: "{app}\Driftdrop.exe"

[Registry]
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "Driftdrop"; ValueData: """{app}\Driftdrop.exe"" --no-open"; Flags: uninsdeletevalue; Tasks: startup

[Run]
Filename: "{app}\Driftdrop.exe"; Description: "Open Driftdrop"; Flags: nowait postinstall skipifsilent

[UninstallRun]
Filename: "{sys}\taskkill.exe"; Parameters: "/f /im Driftdrop.exe"; Flags: runhidden; RunOnceId: "Stop"
