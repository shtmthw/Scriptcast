#!/usr/bin/env bash
# Scriptcast installer for macOS and Arch Linux.
#
#   curl -fsSL https://raw.githubusercontent.com/shtmthw/scriptcast/main/install.sh | bash
#   curl -fsSL https://raw.githubusercontent.com/shtmthw/scriptcast/main/install.sh | bash -s -- --uninstall
#
# It downloads the latest release, checks it against SHA256SUMS and installs
# it for the current user. Without a release (or with SCRIPTCAST_FROM_SOURCE=1)
# it builds from source instead. sudo is used only for pacman.
#
# Settings (environment):
#   SCRIPTCAST_REPO         GitHub owner/repo        (default shtmthw/scriptcast)
#   SCRIPTCAST_REF          branch or tag to build from source (default main)
#   SCRIPTCAST_FROM_SOURCE  1 builds from source even when a release exists
#   SCRIPTCAST_RELEASE_URL  where release assets are (default: the latest
#                           GitHub release); for tests
#   SCRIPTCAST_PREFIX       Linux install prefix     (default ~/.local)
#   SCRIPTCAST_APP_DIR      macOS app folder         (default /Applications,
#                           else ~/Applications)
#   SCRIPTCAST_NO_OPEN      1 does not open the app at the end
#
# It must run on macOS's bash 3.2: no associative arrays, no ${var,,}, no
# mapfile. Everything is inside main(), called on the last line, so a
# download that breaks off runs nothing.

main() {
	set -euo pipefail

	REPO="${SCRIPTCAST_REPO:-shtmthw/scriptcast}"
	REF="${SCRIPTCAST_REF:-main}"
	RELEASE_URL="${SCRIPTCAST_RELEASE_URL:-https://github.com/$REPO/releases/latest/download}"
	GO_VERSION="1.24.13"
	TMP=""
	trap 'cleanup' EXIT

	local uninstall=0
	local arg
	for arg in "$@"; do
		case "$arg" in
			--uninstall) uninstall=1 ;;
			-h | --help)
				usage
				return 0
				;;
			*) die "unknown option $arg (try --help)" ;;
		esac
	done

	OS="$(uname -s)"
	case "$(uname -m)" in
		x86_64 | amd64) ARCH=amd64 ;;
		arm64 | aarch64) ARCH=arm64 ;;
		*) die "this computer's processor ($(uname -m)) is not supported" ;;
	esac

	case "$OS" in
		Darwin)
			if [ "$uninstall" = 1 ]; then uninstall_macos; else install_macos; fi
			;;
		Linux)
			if [ "$uninstall" = 1 ]; then uninstall_linux; else install_linux; fi
			;;
		*) die "Scriptcast runs on macOS and Linux, not $OS" ;;
	esac
}

usage() {
	cat <<'EOF'
Usage: install.sh [--uninstall]
Installs Scriptcast for this user (macOS app, or the Linux app under ~/.local).
EOF
}

say() { printf '==> %s\n' "$*"; }
warn() { printf 'Warning: %s\n' "$*" >&2; }
die() {
	printf 'Error: %s\n' "$*" >&2
	exit 1
}

cleanup() {
	if [ -n "${TMP:-}" ] && [ -d "$TMP" ]; then
		rm -rf "$TMP"
	fi
}

tmpdir() {
	if [ -z "$TMP" ]; then
		TMP="$(mktemp -d 2>/dev/null || mktemp -d -t scriptcast)"
	fi
}

# fetch URL FILE: downloads quietly; fails on HTTP errors.
fetch() {
	curl -fsSL --proto '=https,http' --retry 2 --connect-timeout 20 -o "$2" "$1"
}

sha256_check() {
	# sha256_check DIR FILE: FILE's line in DIR/SHA256SUMS must match.
	local dir="$1" file="$2" line
	line="$(grep "  $file\$" "$dir/SHA256SUMS" || true)"
	[ -n "$line" ] || die "SHA256SUMS has no entry for $file; the release is incomplete"
	if command -v sha256sum >/dev/null 2>&1; then
		(cd "$dir" && printf '%s\n' "$line" | sha256sum -c - >/dev/null) || die "$file does not match its SHA-256 checksum; nothing was installed"
	else
		(cd "$dir" && printf '%s\n' "$line" | shasum -a 256 -c - >/dev/null) || die "$file does not match its SHA-256 checksum; nothing was installed"
	fi
	say "Checked $file against SHA256SUMS"
}

# download_release ASSET: puts ASSET and SHA256SUMS in $TMP and checks them.
# Returns 1 (without output) when there is no release yet.
download_release() {
	local asset="$1"
	tmpdir
	if [ "${SCRIPTCAST_FROM_SOURCE:-}" = 1 ]; then
		return 1
	fi
	# Only "not found" means there is no release yet; any other failure
	# stops here rather than quietly building from source.
	local code
	code="$(curl -sSL --proto '=https,http' --retry 2 --connect-timeout 20 -o "$TMP/SHA256SUMS" -w '%{http_code}' "$RELEASE_URL/SHA256SUMS" 2>/dev/null || true)"
	[ "$code" = 000 ] && code=""
	case "$code" in
		200) ;;
		404) return 1 ;;
		"") die "no answer from $RELEASE_URL; check the internet connection and try again" ;;
		*) die "$RELEASE_URL answered HTTP $code; try again later" ;;
	esac
	say "Downloading $asset"
	fetch "$RELEASE_URL/$asset" "$TMP/$asset" || die "cannot download $RELEASE_URL/$asset"
	sha256_check "$TMP" "$asset"
}

# source_tree: downloads the source and prints its folder.
source_tree() {
	tmpdir
	local url="https://codeload.github.com/$REPO/tar.gz/$REF"
	say "Downloading the source ($REPO, $REF)" >&2
	fetch "$url" "$TMP/source.tar.gz" || die "cannot download $url"
	mkdir -p "$TMP/src"
	tar -xzf "$TMP/source.tar.gz" -C "$TMP/src"
	local dir
	for dir in "$TMP"/src/*; do
		if [ -d "$dir" ]; then
			printf '%s\n' "$dir"
			return 0
		fi
	done
	die "the source download is empty"
}

# installed_version CORE: what an installed core reports ("scriptcast v0.1.3
# (commit …)"), or nothing when there is none.
installed_version() {
	[ -x "$1" ] || return 0
	"$1" version 2>/dev/null | head -n 1 || true
}

path_hint() {
	case ":$PATH:" in
		*":$1:"*) ;;
		*)
			warn "$1 is not on your PATH, so the scriptcast command is not found yet."
			echo "  Add this line to ~/.zprofile (zsh) or ~/.bash_profile (bash), then open a new terminal:"
			echo "    export PATH=\"$1:\$PATH\""
			;;
	esac
}

# macOS ------------------------------------------------------------------------

app_dir() {
	if [ -n "${SCRIPTCAST_APP_DIR:-}" ]; then
		mkdir -p "$SCRIPTCAST_APP_DIR"
		printf '%s\n' "$SCRIPTCAST_APP_DIR"
	elif [ -w /Applications ]; then
		printf '%s\n' /Applications
	else
		mkdir -p "$HOME/Applications"
		printf '%s\n' "$HOME/Applications"
	fi
}

install_macos() {
	local major
	major="$(sw_vers -productVersion 2>/dev/null | cut -d. -f1)"
	if [ -n "$major" ] && [ "$major" -lt 14 ] 2>/dev/null; then
		die "Scriptcast needs macOS 14 (Sonoma) or later"
	fi
	local app
	if download_release Scriptcast-macos.zip; then
		mkdir -p "$TMP/app"
		ditto -x -k "$TMP/Scriptcast-macos.zip" "$TMP/app"
		app="$TMP/app/Scriptcast.app"
	else
		say "No release to download; building from source"
		app="$(build_macos)"
	fi
	[ -d "$app" ] || die "the download has no Scriptcast.app"

	local dest old=""
	dest="$(app_dir)"
	if [ -d "$dest/Scriptcast.app" ]; then
		old="$(installed_version "$dest/Scriptcast.app/Contents/Helpers/scriptcast")"
		osascript -e 'quit app "Scriptcast"' >/dev/null 2>&1 || true
		rm -rf "$dest/Scriptcast.app"
	fi
	ditto "$app" "$dest/Scriptcast.app"
	# A download with curl carries no quarantine flag; remove one if a copy
	# was made from a browser download.
	xattr -dr com.apple.quarantine "$dest/Scriptcast.app" 2>/dev/null || true
	if [ -n "$old" ]; then
		say "Updated $dest/Scriptcast.app (was $old)"
	else
		say "Installed $dest/Scriptcast.app"
	fi

	mkdir -p "$HOME/.local/bin"
	ln -sf "$dest/Scriptcast.app/Contents/Helpers/scriptcast" "$HOME/.local/bin/scriptcast"
	say "Linked the scriptcast command into ~/.local/bin"
	"$HOME/.local/bin/scriptcast" version || true
	path_hint "$HOME/.local/bin"

	if [ "${SCRIPTCAST_NO_OPEN:-}" != 1 ]; then
		open "$dest/Scriptcast.app" || true
	fi
	echo
	echo "Scriptcast is installed. Open it, then Settings (Cmd-,) to connect ElevenLabs and Google Drive."
}

build_macos() {
	if ! xcode-select -p >/dev/null 2>&1; then
		xcode-select --install >/dev/null 2>&1 || true
		die "Install the Command Line Tools in the window that just opened, then run this command again."
	fi
	local src
	src="$(source_tree)"
	ensure_go_macos
	say "Building Scriptcast.app (a few minutes)" >&2
	(cd "$src" && VERSION="source-$REF" OUT="$src/dist" scripts/build-macos.sh >&2) || die "the build failed"
	printf '%s\n' "$src/dist/Scriptcast.app"
}

go_ok() {
	command -v go >/dev/null 2>&1 || return 1
	local v
	v="$(go env GOVERSION 2>/dev/null | sed 's/^go//')"
	case "$v" in
		1.2[4-9]* | 1.[3-9][0-9]* | [2-9].*) return 0 ;;
	esac
	return 1
}

ensure_go_macos() {
	if go_ok; then
		return 0
	fi
	tmpdir
	local arch="$ARCH" file sum
	file="go$GO_VERSION.darwin-$arch.tar.gz"
	say "Downloading Go $GO_VERSION to a temporary folder" >&2
	fetch "https://go.dev/dl/?mode=json&include=all" "$TMP/go.json" || die "cannot read the Go download list"
	# The JSON lists "filename" before "sha256" in each file's entry.
	sum="$(awk -v f="\"$file\"" '
		index($0, "\"filename\"") && index($0, f) { found = 1; next }
		found && index($0, "\"sha256\"") { gsub(/.*"sha256": *"|".*/, ""); print; exit }
	' "$TMP/go.json")"
	[ -n "$sum" ] || die "cannot find the checksum of $file"
	fetch "https://go.dev/dl/$file" "$TMP/$file" || die "cannot download $file"
	printf '%s  %s\n' "$sum" "$file" >"$TMP/go.sha256"
	(cd "$TMP" && shasum -a 256 -c go.sha256 >/dev/null) || die "$file does not match its SHA-256 checksum"
	tar -xzf "$TMP/$file" -C "$TMP"
	PATH="$TMP/go/bin:$PATH"
	export PATH
	go_ok || die "the downloaded Go does not run"
}

uninstall_macos() {
	osascript -e 'quit app "Scriptcast"' >/dev/null 2>&1 || true
	local d removed=0
	for d in "${SCRIPTCAST_APP_DIR:-/Applications}" "$HOME/Applications"; do
		if [ -d "$d/Scriptcast.app" ]; then
			rm -rf "$d/Scriptcast.app"
			say "Removed $d/Scriptcast.app"
			removed=1
		fi
	done
	if [ -L "$HOME/.local/bin/scriptcast" ]; then
		rm -f "$HOME/.local/bin/scriptcast"
		say "Removed ~/.local/bin/scriptcast"
	fi
	[ "$removed" = 1 ] || say "Scriptcast.app was not installed"
	echo "Your settings stay in ~/Library/Application Support/Scriptcast and your keys in the login keychain (items named Scriptcast in Keychain Access)."
}

# Linux ------------------------------------------------------------------------

is_arch() {
	[ -f /etc/arch-release ] && return 0
	[ -r /etc/os-release ] && grep -Eq '^(ID|ID_LIKE)=.*\barch\b' /etc/os-release
}

pacman_needs() {
	# pacman_needs PKG...: installs the packages that are missing, with sudo.
	local missing
	missing="$(pacman -T "$@" 2>/dev/null || true)"
	if [ -z "$missing" ]; then
		return 0
	fi
	say "Installing $(printf '%s ' $missing)with pacman"
	# --noconfirm: stdin is this script, so a prompt would swallow it.
	sudo pacman -S --needed --noconfirm $missing </dev/null || die "pacman could not install: $missing"
}

install_linux() {
	local prefix="${SCRIPTCAST_PREFIX:-$HOME/.local}"
	if is_arch; then
		pacman_needs pyside6 libsecret xdg-utils
	else
		warn "This is not Arch Linux. Install Python 3 with PySide6, libsecret (secret-tool) and xdg-utils with your package manager; Scriptcast is tested on Arch."
	fi
	local asset="scriptcast-linux-$ARCH.tar.gz" tree
	if download_release "$asset"; then
		mkdir -p "$TMP/x"
		tar -xzf "$TMP/$asset" -C "$TMP/x"
		tree="$TMP/x/scriptcast-linux-$ARCH"
	else
		say "No release to download; building from source"
		tree="$(build_linux)"
	fi
	[ -x "$tree/bin/scriptcast" ] || die "the download has no scriptcast core"

	local old
	old="$(installed_version "$prefix/bin/scriptcast")"
	mkdir -p "$prefix/bin" "$prefix/share/scriptcast" "$prefix/share/applications" "$prefix/share/icons/hicolor/scalable/apps"
	install -m 0755 "$tree/bin/scriptcast" "$prefix/bin/scriptcast"
	install -m 0755 "$tree/bin/scriptcast-gui" "$prefix/bin/scriptcast-gui"
	install -m 0755 "$tree/share/scriptcast/scriptcast_gui.py" "$prefix/share/scriptcast/scriptcast_gui.py"
	install -m 0644 "$tree/share/icons/hicolor/scalable/apps/scriptcast.svg" "$prefix/share/icons/hicolor/scalable/apps/scriptcast.svg"
	if [ -f "$tree/share/doc/scriptcast/LICENSE" ]; then
		mkdir -p "$prefix/share/doc/scriptcast"
		install -m 0644 "$tree/share/doc/scriptcast/LICENSE" "$prefix/share/doc/scriptcast/LICENSE"
	fi
	# Menus do not search ~/.local/bin, so the entry runs the launcher by path.
	sed "s|^Exec=.*|Exec=\"$prefix/bin/scriptcast-gui\" %F|" "$tree/share/applications/scriptcast.desktop" >"$prefix/share/applications/scriptcast.desktop"
	chmod 0644 "$prefix/share/applications/scriptcast.desktop"
	command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$prefix/share/applications" >/dev/null 2>&1 || true
	command -v kbuildsycoca6 >/dev/null 2>&1 && kbuildsycoca6 >/dev/null 2>&1 || true
	if [ -n "$old" ]; then
		say "Updated Scriptcast under $prefix (was $old)"
	else
		say "Installed Scriptcast under $prefix"
	fi
	"$prefix/bin/scriptcast" version || true
	path_hint "$prefix/bin"

	if ! python3 -c 'import PySide6' >/dev/null 2>&1; then
		warn "Python cannot import PySide6, so the window will not open; install PySide6 (pacman -S pyside6)."
	fi
	probe_secret_service
	echo
	echo "Start Scriptcast from the application menu, or run: scriptcast-gui"
}

probe_secret_service() {
	if ! command -v secret-tool >/dev/null 2>&1; then
		warn "secret-tool is missing (package libsecret), so keys would be kept in a plain 0600 file."
		return 0
	fi
	local err
	if command -v timeout >/dev/null 2>&1; then
		err="$(timeout 10 secret-tool lookup service Scriptcast account scriptcast-installer-probe 2>&1 >/dev/null </dev/null || true)"
	else
		err="$(secret-tool lookup service Scriptcast account scriptcast-installer-probe 2>&1 >/dev/null </dev/null || true)"
	fi
	if [ -n "$err" ]; then
		warn "No Secret Service answered, so Scriptcast would keep keys in a plain 0600 file."
		echo "  On KDE Plasma: System Settings > KDE Wallet > turn on \"Use KWallet for the Secret Service interface\", then log out and in."
		echo "  Elsewhere: install and start gnome-keyring or KeePassXC (with Secret Service integration on)."
	else
		say "The Secret Service is available for keys"
	fi
}

build_linux() {
	local src
	src="$(source_tree)"
	if ! go_ok; then
		if is_arch; then
			pacman_needs go >&2
		else
			die "building from source needs Go 1.24 or later on PATH"
		fi
	fi
	say "Building Scriptcast (a minute or two)" >&2
	(cd "$src" && VERSION="source-$REF" OUT="$src/dist" ARCHS="$ARCH" scripts/build-linux.sh >&2) || die "the build failed"
	mkdir -p "$TMP/x"
	tar -xzf "$src/dist/scriptcast-linux-$ARCH.tar.gz" -C "$TMP/x"
	printf '%s\n' "$TMP/x/scriptcast-linux-$ARCH"
}

uninstall_linux() {
	local prefix="${SCRIPTCAST_PREFIX:-$HOME/.local}" f
	for f in "$prefix/bin/scriptcast" "$prefix/bin/scriptcast-gui" "$prefix/share/applications/scriptcast.desktop" "$prefix/share/icons/hicolor/scalable/apps/scriptcast.svg"; do
		if [ -e "$f" ]; then
			rm -f "$f"
			say "Removed $f"
		fi
	done
	if [ -d "$prefix/share/scriptcast" ]; then
		rm -rf "$prefix/share/scriptcast"
		say "Removed $prefix/share/scriptcast"
	fi
	if [ -d "$prefix/share/doc/scriptcast" ]; then
		rm -rf "$prefix/share/doc/scriptcast"
		say "Removed $prefix/share/doc/scriptcast"
	fi
	command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$prefix/share/applications" >/dev/null 2>&1 || true
	echo "Your settings stay in ~/.config/scriptcast and your keys in the Secret Service (KWallet), under \"Scriptcast\"."
}

main "$@"
