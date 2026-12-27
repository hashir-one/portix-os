#!/usr/bin/env bash
# Builds the minimal Bionic ARM64 QEMU native library closure from Termux packages
# and copies normalized *.so files into android-app/app/src/main/jniLibs/arm64-v8a/.
# Runs inside WSL Ubuntu. Does NOT touch libportix.so or libcloudflared.so.
set -euo pipefail

REPO_ROOT="${1:-/mnt/d/PROJECS/portix-android}"
JNILIBS_DIR="$REPO_ROOT/android-app/app/src/main/jniLibs/arm64-v8a"
NOTICES_FILE="$REPO_ROOT/THIRD_PARTY_NOTICES.md"
WORK_DIR="/tmp/portix-qemu-build"
CACHE_DIR="/tmp/portix-termux-cache"

mkdir -p "$WORK_DIR" "$CACHE_DIR" "$JNILIBS_DIR"

python3 - "$WORK_DIR" "$CACHE_DIR" "$JNILIBS_DIR" "$NOTICES_FILE" <<'PY'
import os
import re
import shutil
import subprocess
import sys
import urllib.request
from collections import deque
from pathlib import Path

work_dir = Path(sys.argv[1])
cache_dir = Path(sys.argv[2])
jnilibs_dir = Path(sys.argv[3])
notices_file = Path(sys.argv[4])

BASE_URL = "https://packages.termux.dev/apt/termux-main/"
INDEX_PATH = cache_dir / "Packages"

if not INDEX_PATH.exists():
    print("[qemu-build] Downloading Termux aarch64 Packages index...")
    urllib.request.urlretrieve(BASE_URL + "dists/stable/main/binary-aarch64/Packages", INDEX_PATH)

text = INDEX_PATH.read_text(encoding="utf-8", errors="replace")
pkgs = {}
for block in re.split(r"\n\n+", text.strip()):
    rec = {}
    cur_key = None
    for line in block.splitlines():
        if line.startswith(" ") and cur_key:
            rec[cur_key] += " " + line.strip()
        elif ":" in line:
            k, v = line.split(":", 1)
            cur_key = k.strip()
            rec[cur_key] = v.strip()
    if "Package" in rec:
        pkgs[rec["Package"]] = rec

# Skip huge non-library data packages & tools that qemu-system-aarch64 doesn't need for direct -kernel boot
SKIP_PKGS = {
    "qemu-common",
    "python",
    "resolv-conf",
    "ca-certificates",
    "bash",
    "coreutils",
    "dash",
    "termux-tools",
    "termux-exec",
    "termux-licenses",
    "ncurses-utils",
    "command-not-found",
    "dos2unix",
    "debianutils",
    "diffutils",
    "findutils",
    "grep",
    "sed",
    "tar",
    "gzip",
    "xz-utils",
    "bzip2",
    "procps",
    "psmisc",
    "util-linux",
    "net-tools",
    "less",
    "nano",
    "inetutils",
    "apt",
    "dpkg",
    "gpgv",
    "krb5",  # only if actually DT_NEEDED we re-add explicitly below
    "fontconfig",
    "freetype",
    "harfbuzz",
    "cairo",
    "pango",
    "libx11",
    "libxcb",
    "xorgproto",
    "mesa",
    "vulkan-loader",
}

def parse_depends(dep_str):
    if not dep_str:
        return []
    out = []
    for part in dep_str.split(","):
        alt = part.split("|")[0].strip()
        name = re.split(r"\s|\(", alt)[0].strip()
        if name:
            out.append(name)
    return out

def download_and_extract_deb(pkg_name, stage_dir):
    rec = pkgs.get(pkg_name)
    if not rec or "Filename" not in rec:
        return False
    deb_name = Path(rec["Filename"]).name
    deb_path = cache_dir / deb_name
    if not deb_path.exists():
        url = BASE_URL + rec["Filename"]
        print(f"  [dl] {pkg_name} {rec.get('Version', '')}")
        urllib.request.urlretrieve(url, deb_path)
    subprocess.run(["dpkg-deb", "-x", str(deb_path), str(stage_dir)], check=True)
    return True

stage_dir = work_dir / "stage"
if stage_dir.exists():
    shutil.rmtree(stage_dir)
stage_dir.mkdir(parents=True)

# BFS over Depends of qemu-system-aarch64-headless (starting fresh)
visited = set()
queue = deque(["qemu-system-aarch64-headless"])
extracted_pkgs = []

while queue:
    name = queue.popleft()
    if name in visited or name in SKIP_PKGS:
        continue
    if name not in pkgs:
        continue
    visited.add(name)
    if download_and_extract_deb(name, stage_dir):
        extracted_pkgs.append((name, pkgs[name].get("Version", "")))
        for dep in parse_depends(pkgs[name].get("Depends", "")):
            if dep not in visited and dep not in SKIP_PKGS:
                queue.append(dep)

qemu_bin = stage_dir / "data/data/com.termux/files/usr/bin/qemu-system-aarch64"
lib_root = stage_dir / "data/data/com.termux/files/usr/lib"
if not qemu_bin.exists():
    sys.exit(f"ERROR: qemu-system-aarch64 not found at {qemu_bin}")

# Build lookup map of all extracted .so files (including symlinks resolving inside stage_dir)
available_libs = {}
for root, _, files in os.walk(lib_root):
    root_p = Path(root)
    for fn in files:
        if ".so" not in fn:
            continue
        fp = root_p / fn
        # Skip subdirs except top-level lib and pulseaudio (Termux puts libpulsecommon there)
        rel = fp.relative_to(lib_root)
        if len(rel.parts) > 2:
            continue
        if fp.is_symlink():
            target = os.readlink(fp)
            real = (fp.parent / target).resolve() if not os.path.isabs(target) else stage_dir / target.lstrip("/")
            if real.exists() and real.is_file():
                available_libs.setdefault(fn, real)
        elif fp.is_file():
            available_libs.setdefault(fn, fp)

def read_needed(elf_path):
    out = subprocess.check_output(["readelf", "-d", str(elf_path)], text=True, errors="replace")
    needed = []
    for line in out.splitlines():
        m = re.search(r"\(NEEDED\)\s+Shared library:\s+\[([^\]]+)\]", line)
        if m:
            needed.append(m.group(1))
    return needed

def read_soname(elf_path):
    out = subprocess.check_output(["readelf", "-d", str(elf_path)], text=True, errors="replace")
    for line in out.splitlines():
        m = re.search(r"\(SONAME\)\s+Library soname:\s+\[([^\]]+)\]", line)
        if m:
            return m.group(1)
    return ""

# Android Bionic system libraries present in /system/lib64 (API 26+)
SYSTEM_LIBS = {
    "libc.so",
    "libm.so",
    "libdl.so",
    "liblog.so",
    "libandroid.so",
    "libEGL.so",
    "libGLESv2.so",
    "libGLESv3.so",
    "libOpenSLES.so",
    "libaaudio.so",
    "libmediandk.so",
    "libnativewindow.so",
    "libsync.so",
    "libstdc++.so",
    "libz.so",  # unversioned Android zlib; Termux libz.so.1 IS bundled separately
}

# Walk DT_NEEDED closure starting from qemu-system-aarch64
chosen_by_real = {}   # real_path -> set of aliases (DT_NEEDED names pointing to it)
missing = set()
elf_queue = deque([qemu_bin])
scanned = set()

while elf_queue:
    cur = elf_queue.popleft()
    if cur in scanned:
        continue
    scanned.add(cur)
    for dep in read_needed(cur):
        if dep in SYSTEM_LIBS:
            continue
        if dep in available_libs:
            real = available_libs[dep]
            chosen_by_real.setdefault(real, set()).add(dep)
            if real not in scanned:
                elf_queue.append(real)
        else:
            # Try fetching any skipped pkg that might own it (e.g. krb5)
            missing.add(dep)

print(f"[qemu-build] Initial closure: {len(chosen_by_real)} shared libraries; missing={sorted(missing)}")

# If any DT_NEEDED was missing due to SKIP_PKGS, pull common candidates automatically
EXTRA_MAP = {
    "libgssapi_krb5.so": "krb5",
    "libkrb5.so": "krb5",
    "libcom_err.so": "krb5",
    "libk5crypto.so": "krb5",
    "libresolv.so": "libresolv-wrapper",
}
pulled_extra = False
for m in list(missing):
    for prefix, pkg in EXTRA_MAP.items():
        if m.startswith(prefix) and pkg in pkgs and pkg not in visited:
            print(f"[qemu-build] Pulling extra pkg {pkg} for {m}")
            download_and_extract_deb(pkg, stage_dir)
            extracted_pkgs.append((pkg, pkgs[pkg].get("Version", "")))
            visited.add(pkg)
            pulled_extra = True

if pulled_extra:
    # Refresh available_libs and rescan
    for root, _, files in os.walk(lib_root):
        root_p = Path(root)
        for fn in files:
            if ".so" not in fn:
                continue
            fp = root_p / fn
            rel = fp.relative_to(lib_root)
            if len(rel.parts) > 2:
                continue
            if fp.is_symlink():
                target = os.readlink(fp)
                real = (fp.parent / target).resolve() if not os.path.isabs(target) else stage_dir / target.lstrip("/")
                if real.exists() and real.is_file():
                    available_libs.setdefault(fn, real)
            elif fp.is_file():
                available_libs.setdefault(fn, fp)
    missing = set()
    chosen_by_real = {}
    scanned = set()
    elf_queue = deque([qemu_bin])
    while elf_queue:
        cur = elf_queue.popleft()
        if cur in scanned:
            continue
        scanned.add(cur)
        for dep in read_needed(cur):
            if dep in SYSTEM_LIBS:
                continue
            if dep in available_libs:
                real = available_libs[dep]
                chosen_by_real.setdefault(real, set()).add(dep)
                if real not in scanned:
                    elf_queue.append(real)
            else:
                missing.add(dep)

if missing:
    print(f"WARNING: Missing DT_NEEDED libraries: {sorted(missing)}", file=sys.stderr)
    # Write report and fail so we never silently ship a broken QEMU binary
    sys.exit(2)

def normalize_so_name(name):
    if re.fullmatch(r"lib[A-Za-z0-9._+-]+\.so", name):
        return name
    # Convert libfoo.so.1.2.3 -> libfoo_so_1_2_3.so so AGP packages it and avoids colliding with system libs
    if ".so." in name:
        base, ver = name.split(".so.", 1)
        clean_ver = re.sub(r"[^A-Za-z0-9_]", "_", ver)
        return f"{base}_so_{clean_ver}.so"
    clean = re.sub(r"[^A-Za-z0-9._+-]", "_", name)
    return clean if clean.endswith(".so") else clean + ".so"

# Map every original DT_NEEDED alias -> normalized unique output filename
alias_to_new = {}
real_to_new = {}
used_names = {"libportix.so", "libcloudflared.so", "libqemu-system-aarch64.so"}

for real in sorted(chosen_by_real.keys(), key=lambda p: p.name):
    aliases = sorted(chosen_by_real[real])
    # Pick shortest alias (usually SONAME like libglib-2.0.so.0) for deterministic naming
    preferred = aliases[0]
    candidate = normalize_so_name(preferred)
    if candidate in used_names:
        candidate = normalize_so_name(real.name)
    used_names.add(candidate)
    real_to_new[real] = candidate
    for a in aliases:
        alias_to_new[a] = candidate
    son = read_soname(real)
    if son:
        alias_to_new[son] = candidate

# Clean old QEMU libs in jniLibs (preserve libportix.so and libcloudflared.so!)
out_dir = work_dir / "out"
if out_dir.exists():
    shutil.rmtree(out_dir)
out_dir.mkdir(parents=True)

# Copy + patchelf QEMU binary
dst_qemu = out_dir / "libqemu-system-aarch64.so"
shutil.copy2(qemu_bin, dst_qemu)
os.chmod(dst_qemu, 0o755)

def patch_elf(elf_path, new_soname=None):
    args = ["patchelf", "--set-rpath", "$ORIGIN"]
    if new_soname:
        args += ["--set-soname", new_soname]
    for dep in read_needed(elf_path):
        if dep in alias_to_new and alias_to_new[dep] != dep:
            args += ["--replace-needed", dep, alias_to_new[dep]]
    args.append(str(elf_path))
    subprocess.run(args, check=True)

patch_elf(dst_qemu)

for real, new_name in real_to_new.items():
    dst = out_dir / new_name
    shutil.copy2(real, dst)
    os.chmod(dst, 0o755)
    patch_elf(dst, new_soname=new_name)

# Verify zero unresolved non-system DT_NEEDED in out_dir
out_names = {p.name for p in out_dir.iterdir()}
for p in sorted(out_dir.iterdir()):
    for dep in read_needed(p):
        if dep not in SYSTEM_LIBS and dep not in out_names:
            sys.exit(f"POST-PATCH ERROR: {p.name} needs {dep}, not found in output!")

# Check ELF interpreter on qemu binary
interp = subprocess.check_output(["readelf", "-l", str(dst_qemu)], text=True, errors="replace")
m_interp = re.search(r"Requesting program interpreter:\s*([^\]]+)", interp)
print(f"[qemu-build] Interpreter: {m_interp.group(1) if m_interp else 'none'}")

# Sync out_dir into jniLibs (preserving libportix.so and libcloudflared.so)
for existing in list(jnilibs_dir.glob("*.so")):
    if existing.name not in ("libportix.so", "libcloudflared.so"):
        existing.unlink()

total_bytes = 0
for p in sorted(out_dir.iterdir()):
    shutil.copy2(p, jnilibs_dir / p.name)
    total_bytes += p.stat().st_size

print(f"[qemu-build] Installed {len(out_names)} files ({total_bytes / (1024*1024):.1f} MB uncompressed) to {jnilibs_dir}")

# Write THIRD_PARTY_NOTICES.md
lines = [
    "# Third-Party Notices (Portix Android Docker VM)",
    "",
    "Portix Android bundles prebuilt Bionic ARM64 binaries from the Termux repository for local unrooted virtualization:",
    "",
    "- **QEMU (`qemu-system-aarch64-headless`)**: GPL-2.0 — https://www.qemu.org/ / https://packages.termux.dev/",
    "- **Alpine Linux (`linux-virt`, `alpine-minirootfs`, Docker Engine)**: MIT / GPL-2.0 / Apache-2.0 — https://alpinelinux.org/",
    "",
    "## Termux Packages Referenced",
    "",
]
for name, ver in sorted(set(extracted_pkgs)):
    lines.append(f"- `{name}` (`{ver}`)")
notices_file.write_text("\n".join(lines) + "\n", encoding="utf-8")
print(f"[qemu-build] Wrote {notices_file}")
PY
