#!/bin/sh
# SPDX-License-Identifier: GPL-3.0-or-later
set -eu

# Run from the root of a source tree after go mod vendor.
destination=$1
mkdir -p "$destination/go"
goroot=$(go env GOROOT)
go_license="$goroot/LICENSE"
if [ ! -f "$go_license" ]; then
    # Homebrew places this license beside libexec instead of under GOROOT.
    go_license="$(dirname "$goroot")/LICENSE"
fi
cp "$go_license" "$destination/go/LICENSE"
if [ -f "$goroot/PATENTS" ]; then
    cp "$goroot/PATENTS" "$destination/go/PATENTS"
fi
find vendor -type f \( -iname 'license*' -o -iname 'copying*' \
    -o -iname 'notice*' -o -iname 'copyright*' -o -iname 'patents*' \
    -o -iname 'unlicense*' \) -exec sh -eu -c '
    destination=$1
    shift
    for file do
        target=$destination/${file#vendor/}
        mkdir -p "$(dirname "$target")"
        cp "$file" "$target"
    done
' sh "$destination" {} +
