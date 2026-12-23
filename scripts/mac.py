from pathlib import Path
import struct
from zipfile import ZipFile, ZipInfo, ZIP_DEFLATED

# Optional standalone cross-build ZIP packager (dist/mac-amd64 and dist/mac-arm64).
# The release workflow instead builds with the Apple SDK and produces a .pkg.
# Align Mach-O slices to 16 KiB, preserving Go's ad hoc signature.
fat = bytearray(struct.pack(">II", 0xcafebabe, 2) + bytes(40))
for i, arch in enumerate(("amd64", "arm64")):
    binary = Path("dist/mac-" + arch).read_bytes()
    magic, cpu, subtype = struct.unpack_from("<III", binary)
    assert magic == 0xfeedfacf
    fat.extend(bytes(-len(fat) % 16384))
    struct.pack_into(">IIIII", fat, 8 + 20*i, cpu, subtype, len(fat), len(binary), 14)
    fat.extend(binary)

with ZipFile("dist/cmproxy-macOS.zip", "w") as archive:
    def add(name, data, mode=0o644):
        entry = ZipInfo("cmproxy/" + name)
        entry.create_system = 3
        entry.external_attr = (0o100000 | mode) << 16
        archive.writestr(entry, data, ZIP_DEFLATED)
    base = "cmproxy.app/Contents/"
    add(base+"MacOS/cmproxy", fat, 0o755)
    add(base+"Info.plist", Path("packaging/Info.plist").read_bytes())
    add(base+"Resources/icon.icns", Path("packaging/icon.icns").read_bytes())
    add("Install.command", b"""#!/bin/sh
set -eu
cd "$(dirname "$0")"
mkdir -p "$HOME/Applications"
dest="$HOME/Applications/cmproxy.app"
if [ -e "$dest" ]; then
    echo "cmproxy already exists in ~/Applications. Move the old version first."
    exit 1
fi
ditto cmproxy.app "$dest"
open "$dest"
""", 0o755)
