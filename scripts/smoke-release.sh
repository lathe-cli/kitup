#!/bin/sh
set -eu

version="${1:?usage: scripts/smoke-release.sh <version>}"
expected=$(git -C "$(dirname "$0")" show "refs/tags/v$version:spec/hosts.json" |
	node -p 'JSON.parse(require("node:fs").readFileSync(0)).hosts.length')
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT INT TERM

deadline=$(($(date +%s) + 1800))

start_check() {
	name="$1"
	dir=$(mktemp -d "$tmp/$name.XXXXXX")
	cd "$dir"
}

index_pending() {
	case "$name" in
		npm) grep -Fq "No matching version found for @kitup/sdk@$version" "$tmp/error" ;;
		rust) grep -Fq 'failed to select a version for the requirement `kitup =' "$tmp/error" ;;
		go|go-cobra)
			grep -Fq -e "unknown revision go/v$version" -e "unknown revision go-cobra/v$version" \
				-e "github.com/lathe-cli/kitup@v$version found, but does not contain package github.com/lathe-cli/kitup/go" "$tmp/error" ;;
		python) grep -Fq 'no version of kitup-sdk==' "$tmp/error" ;;
	esac
}

wait_for_index() {
	while :; do
		if "$@" 2>"$tmp/error"; then
			cat "$tmp/error" >&2
			return 0
		else
			result=$?
		fi
		remaining=$((deadline - $(date +%s)))
		if ! index_pending; then
			cat "$tmp/error" >&2
			return "$result"
		fi
		if [ "$remaining" -le 0 ]; then
			cat "$tmp/error" >&2
			echo "Timed out waiting for $name to find Kitup $version." >&2
			return "$result"
		fi
		delay=30
		if [ "$remaining" -lt "$delay" ]; then delay=$remaining; fi
		echo "$name cannot find Kitup $version yet. Retrying in ${delay}s (${remaining}s left)." >&2
		sleep "$delay"
	done
}

check_hosts() {
	actual=$("$@")
	if [ "$actual" != "$expected" ]; then
		echo "$name: expected $expected hosts, got $actual" >&2
		return 1
	fi
	echo "$name ok: $actual"
}

smoke_npm() {
	start_check npm
	npm init -y >/dev/null
	wait_for_index npm install --prefer-online "@kitup/sdk@$version" >/dev/null
	check_hosts node --input-type=module -e 'import { loadHostSpec } from "@kitup/sdk"; console.log((await loadHostSpec()).hosts.length)'
}

smoke_rust() {
	start_check rust
	cargo init --quiet --bin --name kitup-release-smoke .
	printf '\nkitup = "=%s"\n' "$version" >> Cargo.toml
	cat > src/main.rs <<'RS'
fn main() {
    let hosts = kitup::load_host_spec(None).expect("load host spec");
    println!("{}", hosts.len());
}
RS
	wait_for_index cargo generate-lockfile
	check_hosts cargo run --locked --quiet
}

smoke_go() {
	start_check go
	go mod init kitup-release-smoke >/dev/null
	wait_for_index go get "github.com/lathe-cli/kitup/go@v$version" >/dev/null
	cat > main.go <<'GO'
package main

import (
	"fmt"

	kitup "github.com/lathe-cli/kitup/go"
)

func main() {
	hosts, err := kitup.LoadHostSpec("")
	if err != nil {
		panic(err)
	}
	fmt.Println(len(hosts))
}
GO
	check_hosts go run .
}

smoke_go_cobra() {
	start_check go-cobra
	go mod init kitup-release-smoke-cobra >/dev/null
	wait_for_index go get "github.com/lathe-cli/kitup/go-cobra@v$version" >/dev/null
	core=$(go list -m -f '{{.Version}}' github.com/lathe-cli/kitup/go)
	if [ "$core" != "v$version" ]; then
		echo "go-cobra requires core v$version, got $core" >&2
		return 1
	fi
	cat > main.go <<'GO'
package main

import (
	"fmt"

	kitup "github.com/lathe-cli/kitup/go"
	kitupcobra "github.com/lathe-cli/kitup/go-cobra"
)

func main() {
	cmd := kitupcobra.NewSkillCommand(kitupcobra.Options{})
	if cmd.Use != kitup.InstallUX.SkillUse {
		panic(fmt.Sprintf("expected %s, got %s", kitup.InstallUX.SkillUse, cmd.Use))
	}
	fmt.Printf("go-cobra ok: %s\n", cmd.Use)
}
GO
	go run .
}

smoke_python() {
	start_check python
	check_hosts wait_for_index uv run --refresh --with "kitup-sdk==$version" python -c '
from kitup import load_host_spec

print(len(load_host_spec().hosts))
'
}

smoke_npm
smoke_rust
smoke_go
smoke_go_cobra
smoke_python
