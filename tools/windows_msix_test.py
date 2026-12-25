#!/usr/bin/env python3
"""Find out how the app behaves as an MSIX package (the Microsoft Store format). Throwaway Windows machines only.

Everything is signed with a certificate made during the run, which only this machine trusts. Facts that a Store
release would have to deal with are printed as FACT lines; docs/windows-signing.md records them.
"""
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time

import windows_e2e as e2e

NAME = "DecompQuest.CITest"
PUBLISHER = "CN=DecompQuest CI test, O=not a release"
MANIFEST = f"""<?xml version="1.0" encoding="utf-8"?>
<Package xmlns="http://schemas.microsoft.com/appx/manifest/foundation/windows10"
  xmlns:uap="http://schemas.microsoft.com/appx/manifest/uap/windows10"
  xmlns:rescap="http://schemas.microsoft.com/appx/manifest/foundation/windows10/restrictedcapabilities"
  IgnorableNamespaces="uap rescap">
  <Identity Name="{NAME}" Publisher="{PUBLISHER}" Version="0.0.1.0" ProcessorArchitecture="x64"/>
  <Properties><DisplayName>DecompQuest</DisplayName><PublisherDisplayName>DecompQuest CI test</PublisherDisplayName><Logo>icon.png</Logo></Properties>
  <Dependencies><TargetDeviceFamily Name="Windows.Desktop" MinVersion="10.0.19041.0" MaxVersionTested="10.0.26100.0"/></Dependencies>
  <Resources><Resource Language="en-us"/></Resources>
  <Applications>
    <Application Id="App" Executable="DecompQuest.exe" EntryPoint="Windows.FullTrustApplication">
      <uap:VisualElements DisplayName="DecompQuest" Description="DecompQuest" BackgroundColor="transparent" Square150x150Logo="icon.png" Square44x44Logo="icon.png"/>
    </Application>
  </Applications>
  <Capabilities><Capability Name="internetClient"/><rescap:Capability Name="runFullTrust"/></Capabilities>
</Package>
"""


def fact(text):
    print("FACT", text, flush=True)


def sdk(tool):
    found = sorted(Path(os.environ["ProgramFiles(x86)"]).glob(f"Windows Kits/10/bin/10.*/x64/{tool}"))
    if not found:
        raise AssertionError(f"{tool} is not on this machine")
    return str(found[-1])


def main():
    if os.name != "nt" or not os.environ.get("CI"):
        raise SystemExit("this installs a package and a certificate; it is meant for a throwaway Windows machine")
    evidence = Path(os.environ.get("RUNNER_TEMP", tempfile.gettempdir())) / "evidence"
    evidence.mkdir(exist_ok=True)
    scratch = Path(tempfile.mkdtemp(prefix="dq-msix-"))
    content = scratch / "content"
    content.mkdir()
    flags = f"-s -w -H=windowsgui -X main.version=0.0.0-store -X main.storeBuild=true -X main.registryURL={e2e.serve_registry()}"
    e2e.go_build(content / "DecompQuest.exe", "./app", flags)
    e2e.go_build(scratch / "stub.exe", "./tools/windows_fixture/stubai")
    shutil.copyfile(e2e.ROOT / "app" / "winres" / "icon.png", content / "icon.png")
    (content / "AppxManifest.xml").write_text(MANIFEST, encoding="utf-8")
    package = scratch / "DecompQuest.msix"
    subprocess.run([sdk("makeappx.exe"), "pack", "/o", "/d", str(content), "/p", str(package)], check=True, stdout=subprocess.DEVNULL)
    thumb = e2e.powershell(
        f"$c = New-SelfSignedCertificate -Type CodeSigningCert -Subject '{PUBLISHER}' -CertStoreLocation Cert:\\CurrentUser\\My;"
        f"Export-Certificate -Cert $c -FilePath '{scratch}\\ci.cer' | Out-Null;"
        f"Import-Certificate -FilePath '{scratch}\\ci.cer' -CertStoreLocation Cert:\\LocalMachine\\TrustedPeople | Out-Null; $c.Thumbprint")
    subprocess.run([sdk("signtool.exe"), "sign", "/fd", "SHA256", "/sha1", thumb, str(package)], check=True)
    e2e.powershell(f"Add-AppxPackage -Path '{package}'")
    family = e2e.powershell(f"(Get-AppxPackage {NAME}).PackageFamilyName")
    e2e.passed(f"the package installs ({family})")
    start = e2e.powershell("(Get-StartApps | Where-Object { $_.AppID -like 'DecompQuest.CITest*' }).Name")
    e2e.need(start == "DecompQuest", "it has a Start-menu entry of its own", start)

    launch = ["explorer.exe", f"shell:AppsFolder\\{family}!App"]
    subprocess.run(launch)
    app = e2e.App(6420)
    e2e.wait("the dashboard", lambda: app.get("api/ping")["app"] == "sparecycles", 90)
    e2e.passed("it starts from its Start-menu entry")
    normal = Path(os.environ["APPDATA"]) / "SpareCycles"
    private = Path(os.environ["LOCALAPPDATA"]) / "Packages" / family / "LocalCache" / "Roaming" / "SpareCycles"
    app.post("api/config", {"remoteMode": "off"})
    fact(f"settings land in the normal folder: {(normal / 'config.json').exists()}; in the package's private folder: {(private / 'config.json').exists()}")
    data = private if (private / "config.json").exists() else normal
    updates = app.get("api/update")
    e2e.need(not updates["configured"] and "Store" in updates["message"], "self-update is off and says why", updates)
    e2e.need(not (Path(os.environ["LOCALAPPDATA"]) / "Programs" / "DecompQuest").exists(), "it does not install a second copy of itself")
    subprocess.run(launch)
    time.sleep(8)
    count = e2e.powershell("@(Get-Process DecompQuest -ErrorAction SilentlyContinue).Count; exit 0")
    e2e.need(count == "1", "opening it again does not start a second copy", count)
    e2e.screenshot(evidence / "msix-open.png")

    app.post("api/config", {"autoStart": True})
    run = e2e.powershell(r"(Get-ItemProperty HKCU:\Software\Microsoft\Windows\CurrentVersion\Run).SpareCycles; exit 0")
    fact(f"'start with Windows' entry visible to Windows itself: {bool(run)}")
    app.post("api/config", {"autoStart": False})

    for name in ("claude", "codex"):
        app.post("api/provider/install", {"provider": name})
        try:
            e2e.wait(name, lambda n=name: app.get("api/provider")["install"][n]["done"], 600)
            fact(f"{name} installs from inside the package: True; the app finds it: {app.get('api/provider')[name]['installed']}")
        except AssertionError:
            fact(f"{name} installs from inside the package: False: {app.get('api/provider')['install'][name]}")
    work = Path.home() / "DQ work"
    e2e.build_and_verify(app, data, work, scratch / "stub.exe", evidence)
    e2e.passed("downloaded compilers and tools run from inside the package")

    app.post("api/quit", {})
    time.sleep(3)
    for place, folder in (("the normal folder", normal), ("the private folder", private)):
        fact(f"{place} holds: {sorted(p.name for p in folder.iterdir()) if folder.exists() else 'nothing'}")
    e2e.powershell(f"Get-AppxPackage {NAME} | Remove-AppxPackage")
    time.sleep(3)
    fact(f"after uninstall: settings kept: {(data / 'config.json').exists()}; downloaded tools kept: {(data / 'tools').exists()}; work folder kept: {(work / 'projects').exists()}")
    e2e.powershell(f"Remove-Item Cert:\\CurrentUser\\My\\{thumb}")


if __name__ == "__main__":
    sys.stdout.reconfigure(encoding="utf-8")
    main()
