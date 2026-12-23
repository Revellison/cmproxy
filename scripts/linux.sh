set -eu
root=$(mktemp -d)
chmod 755 "$root"
install -Dm755 dist/cmproxy "$root/usr/bin/cmproxy"
install -Dm644 packaging/icon.png "$root/usr/share/icons/hicolor/256x256/apps/cmproxy.png"
mkdir -p "$root/DEBIAN" "$root/usr/share/applications"
cat > "$root/DEBIAN/control" <<EOF
Package: cmproxy
Architecture: amd64
Version: ${VERSION:-1.1.0}
Maintainer: cmproxy <admin@cmcraft.su>
Depends: pkexec, libcap2-bin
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
cat > "$root/DEBIAN/postinst" <<'EOF'
#!/bin/sh
set -eu
if [ "$1" = configure ]; then
    # Grant only permission to bind the privileged loopback web ports.
    # Do not run the tray or proxy as root and do not change global sysctls.
    if ! setcap cap_net_bind_service=+ep /usr/bin/cmproxy; then
        echo "cmproxy: could not grant CAP_NET_BIND_SERVICE; binding ports 80/443 may fail" >&2
    fi
fi
EOF
chmod 755 "$root/DEBIAN/postinst"
dpkg-deb --root-owner-group --build "$root" dist/cmproxy-amd64.deb
rm -rf "$root"
