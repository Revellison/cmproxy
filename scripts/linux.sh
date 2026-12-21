set -eu
root=$(mktemp -d)
chmod 755 "$root"
install -Dm755 dist/cmproxy "$root/usr/bin/cmproxy"
install -Dm644 packaging/icon.png "$root/usr/share/icons/hicolor/256x256/apps/cmproxy.png"
mkdir -p "$root/DEBIAN" "$root/usr/share/applications"
cat > "$root/DEBIAN/control" <<EOF
Package: cmproxy
Architecture: amd64
Version: 1.0.0
Maintainer: cmproxy <admin@cmcraft.su>
Depends: pkexec
Recommends: libnotify-bin
Description: cmproxy tray proxy for Minecraft Java
EOF
cat > "$root/usr/share/applications/cmproxy.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=cmproxy
Icon=cmproxy
Exec=/usr/bin/cmproxy
Categories=Game;
Terminal=false
EOF
dpkg-deb --root-owner-group --build "$root" dist/cmproxy-amd64.deb
rm -rf "$root"
