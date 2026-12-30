; Standard per-user Windows installer for Tiny Helper.
#ifndef AppVersion
  #error AppVersion is required
#endif
[Setup]
AppId=secularize1.TinyHelper
AppName=Tiny Helper
AppVersion={#AppVersion}
AppPublisher=secularize1
AppPublisherURL=https://github.com/secularize1/Tiny-Helper
AppSupportURL=https://github.com/secularize1/Tiny-Helper/issues
AppUpdatesURL=https://github.com/secularize1/Tiny-Helper/releases/latest
DefaultDirName={localappdata}\Programs\Tiny Helper
DefaultGroupName=Tiny Helper
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0
WizardStyle=modern
DisableStartupPrompt=yes
AppMutex=Local\secularize1.TinyHelper.Running
CloseApplications=no
RestartApplications=no
UninstallDisplayName=Tiny Helper
SetupIconFile=assets\tinyhelper.ico
UninstallDisplayIcon={app}\TinyHelper.exe
Uninstallable=yes
VersionInfoVersion={#AppVersion}.0
VersionInfoDescription=Tiny Helper Setup
SourceDir=..
OutputDir=dist\release
OutputBaseFilename=TinyHelper-Setup
Compression=lzma2
SolidCompression=yes
LicenseFile=dist\installer-notice.txt

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "Create a desktop shortcut / 创建桌面快捷方式"; Flags: unchecked

[Files]
Source: "dist\release\TinyHelper.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "LICENSE"; DestDir: "{app}"; Flags: ignoreversion

[Dirs]
; Inno removes only a newly-created directory if it is empty.
Name: "{code:GetWorkspace}"

[Registry]
Root: HKCU; Subkey: "Software\secularize1\TinyHelper"; ValueType: string; ValueName: "DefaultWorkspace"; ValueData: "{code:GetWorkspace}"; Flags: uninsdeletevalue uninsdeletekeyifempty

[Icons]
Name: "{autoprograms}\Tiny Helper"; Filename: "{app}\TinyHelper.exe"; WorkingDir: "{app}"
Name: "{autodesktop}\Tiny Helper"; Filename: "{app}\TinyHelper.exe"; WorkingDir: "{app}"; Tasks: desktopicon

[Run]
Filename: "{app}\TinyHelper.exe"; Description: "Launch Tiny Helper / 启动 Tiny Helper"; WorkingDir: "{app}"; Flags: postinstall nowait skipifsilent unchecked

[Code]
var
  WorkspacePage: TInputDirWizardPage;

function GetWorkspace(Param: String): String;
begin
  Result := Trim(WorkspacePage.Values[0]);
end;

procedure InitializeWizard;
var
  DefaultWorkspace, Previous: String;
begin
  WorkspacePage := CreateInputDirPage(wpSelectDir,
    'Default workspace / 默认工作区',
    'Pick a folder for local Agent tasks. / 选择本地 Agent 的默认文件夹。',
    'This is not an OS sandbox. Existing chats and user files will not be overwritten or removed. / 此路径不是系统沙箱；卸载保留用户项目文件；可选择清除应用自己的数据。',
    False, '');
  WorkspacePage.Add('Workspace / 工作区：');
  if DirExists('D:\Documents') then
    DefaultWorkspace := 'D:\Documents\Tiny Helper'
  else
    DefaultWorkspace := ExpandConstant('{userdocs}\Tiny Helper');
  if RegQueryStringValue(HKCU, 'Software\secularize1\TinyHelper', 'DefaultWorkspace', Previous) and DirExists(Previous) then
    DefaultWorkspace := Previous;
  // Respect explicitly selected directory, including automation of isolated installs.
  Previous := ExpandConstant('{param:WORKSPACE|}');
  if Previous <> '' then DefaultWorkspace := Previous;
  WorkspacePage.Values[0] := DefaultWorkspace;
end;

function ValidateWorkspace: String;
var
  Path, AppPath, DataPath, Drive: String;
begin
  Result := '';
  Path := GetWorkspace('');
  Drive := ExtractFileDrive(Path);
  if Length(Path) < 4 then
    Result := 'Select an absolute folder on a local drive. / 请选择本地磁盘中的绝对路径。'
  else if (Length(Drive) <> 2) or (Path[2] <> ':') or (Path[3] <> '\') then
    Result := 'Select an absolute folder on a local drive. / 请选择本地磁盘中的绝对路径。'
  else if not DirExists(Drive + '\') then
    Result := 'The selected drive does not exist. / 所选磁盘不存在。'
  else if Pos('..', Path) > 0 then
    Result := 'Use a direct folder path without parent traversal. / 请选择直接的文件夹路径。'
  else begin
    Path := ExpandFileName(Path);
    WorkspacePage.Values[0] := Path;
    AppPath := AddBackslash(ExpandFileName(WizardDirValue));
    if (Pos(LowerCase(AppPath), LowerCase(AddBackslash(Path))) = 1) or
       (Pos(LowerCase(AddBackslash(Path)), LowerCase(AppPath)) = 1) then
      Result := 'The workspace must be separate from the installation folder. / 工作区须独立于安装目录。'
    else begin
      DataPath := AddBackslash(ExpandFileName(ExpandConstant('{localappdata}\TinyHelper')));
      if (Pos(LowerCase(DataPath), LowerCase(AddBackslash(Path))) = 1) or
         (Pos(LowerCase(AddBackslash(Path)), LowerCase(DataPath)) = 1) then
        Result := 'The workspace must be separate from app data. / 工作区须独立于应用数据目录。';
    end;
  end;
end;

function NextButtonClick(CurPageID: Integer): Boolean;
var
  ErrorText: String;
begin
  Result := True;
  if CurPageID = WorkspacePage.ID then begin
    ErrorText := ValidateWorkspace;
    if ErrorText <> '' then begin
      MsgBox(ErrorText, mbError, MB_OK);
      Result := False;
    end;
  end;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  Result := ValidateWorkspace; { Also validate silent installation parameters. }
end;

{ The standard uninstaller already removes registered program files,
  shortcuts, and registry entries. The app handles only its own residuals,
  before removal of its executable/registration. Never delete a project. }
procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  Mode, Params, MessageText: String;
  ResultCode: Integer;
begin
  if CurUninstallStep <> usUninstall then Exit;
  Mode := 'keep';
  if UninstallSilent then begin
    { Silent automation does not imply consent to erase chat history. }
    if ExpandConstant('{param:PURGEDATA|0}') = '1' then Mode := 'purge';
  end else begin
    MessageText := 'Remove local chat history, settings and saved API keys as well?' + #13#10 +
      'Yes: full cleanup. No: keep history and settings for a reinstall.' + #13#10#13#10 +
      '是否同时删除本机聊天记录、配置以及已加密保存的 API Key？' + #13#10 +
      '是：彻底清理。否：保留历史与配置以备重新安装。' + #13#10 +
      '两种选择都会清除应用缓存、日志与程序更新残留，不会删除工作区中的用户文件。';
    if MsgBox(MessageText, mbConfirmation, MB_YESNO) = IDYES then Mode := 'purge';
  end;
  Params := '--uninstall-cleanup=' + Mode;
  ResultCode := -1;
  if not Exec(ExpandConstant('{app}\TinyHelper.exe'), Params, ExpandConstant('{app}'), SW_HIDE, ewWaitUntilTerminated, ResultCode) or (ResultCode <> 0) then begin
    Log('Application data cleanup could not be fully verified.');
    if not UninstallSilent then
      MsgBox('Some app data could not be safely removed (for example, protected user files or files in use). The standard uninstall will continue.' + #13#10 +
        '部分应用数据无法安全清除（可能存在用户文件或文件被占用）。程序仍会卸载，请检查：' + #13#10 +
        ExpandConstant('{localappdata}\TinyHelper'), mbInformation, MB_OK);
  end;
end;
