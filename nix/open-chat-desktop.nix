{
  lib,
  stdenv,
  fetchurl,
  autoPatchelfHook,
  makeWrapper,
  gtk4,
  webkitgtk_6_0,
  libsoup_3,
  glib,
  gdk-pixbuf,
  pango,
  cairo,
  graphene,
  harfbuzz,
  libepoxy,
  libglvnd,
  zlib,
  openssl,
  version ? "0.1.0",
  releaseTag ? "desktop-v${version}",
}:

let
  asset = "open-chat-desktop-core-v${version}-linux-amd64";
in
stdenv.mkDerivation (finalAttrs: {
  pname = "open-chat-desktop";
  inherit version;

  # The core desktop client is published as its own listing in the public
  # open-chat-go repository. It embeds the Go runtime and the core frontend;
  # only the GTK/WebKit host libraries are external.
  src = fetchurl {
    url = "https://git.msgmate.io/open-chat/open-chat-go/releases/download/${releaseTag}/${asset}";
    hash = "sha256-/4b1KA25YVTfCYkN41XCd6k3x1rade60tkqnSkCiqj4=";
  };

  nativeBuildInputs = [
    autoPatchelfHook
    makeWrapper
  ];

  buildInputs = [
    gtk4
    webkitgtk_6_0
    libsoup_3
    glib
    gdk-pixbuf
    pango
    cairo
    graphene
    harfbuzz
    libepoxy
    libglvnd
    zlib
    openssl
    stdenv.cc.cc.lib
  ];

  dontUnpack = true;
  dontConfigure = true;
  dontBuild = true;

  installPhase = ''
    runHook preInstall

    install -Dm755 "$src" "$out/bin/open-chat-desktop"

    # WebKitGTK's DMA-BUF renderer is not available on every GPU/NixOS host;
    # the compositing fallback is slower but renders everywhere. Both are
    # defaults so a user can still override them.
    wrapProgram "$out/bin/open-chat-desktop" \
      --set-default WEBKIT_DISABLE_DMABUF_RENDERER 1 \
      --set-default WEBKIT_DISABLE_COMPOSITING_MODE 1

    mkdir -p "$out/share/applications"
    cat > "$out/share/applications/open-chat-desktop.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=Open Chat
Comment=Open-Chat Go desktop client
Exec=open-chat-desktop
Terminal=false
Categories=Network;Chat;InstantMessaging;
EOF

    runHook postInstall
  '';

  passthru = {
    inherit releaseTag;
  };

  meta = {
    description = "Open-Chat Go desktop client (core)";
    homepage = "https://git.msgmate.io/open-chat/open-chat-go";
    changelog = "https://git.msgmate.io/open-chat/open-chat-go/releases/tag/${releaseTag}";
    mainProgram = "open-chat-desktop";
    platforms = [ "x86_64-linux" ];
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
  };
})
