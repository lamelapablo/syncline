#!/bin/bash
# prepare.sh v0.1.0 <folder>: writes there what the AUR needs for a version that is
# already released. The folder may be a clone of the AUR's repository.
set -euo pipefail

if [ $# -ne 2 ]; then
  echo "usage: prepare.sh <version> <folder>" >&2
  exit 2
fi
version=${1#v}
if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "$1 is not a final version such as v0.1.0; the AUR only gets those" >&2
  exit 2
fi
here=$(dirname "$(realpath "$0")")
url=https://github.com/lamelapablo/syncline/releases/download/v$version/syncline-$version-1-x86_64.pkg.tar.zst
sum=$(curl -fsSL "$url" | sha256sum | cut -d' ' -f1)

mkdir -p "$2"
sed "s/@VERSION@/$version/; s/@SHA256@/$sum/" "$here/PKGBUILD" > "$2/PKGBUILD"
cp "$here/../arch/syncline.install" "$2/"
cd "$2"
makepkg --printsrcinfo > .SRCINFO
