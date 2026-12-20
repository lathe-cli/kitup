#!/bin/sh
set -eu

version="${1:?usage: scripts/smoke-release.sh <version>}"
expected=$(git -C "$(dirname "$0")" show "refs/tags/v$version:spec/hosts.json" |
	node -p 'JSON.parse(require("node:fs").readFileSync(0)).hosts.length')
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT INT TERM

retry() {
	name="$1"
	shift
	attempt=1
	while ! "$@"; do
		if [ "$attempt" -ge 6 ]; then
			echo "$name failed after $attempt attempts" >&2
			return 1
		fi
		attempt=$((attempt + 1))
		sleep 10
	done
}

check_hosts() {
	actual=$("$@") || return 1
	if [ "$actual" != "$expected" ]; then
		echo "$name: expected $expected hosts, got $actual" >&2
		return 1
	fi
	echo "$name ok: $actual"
}

smoke_npm() {
	dir="$(mktemp -d "$tmp/npm.XXXXXX")"
	cd "$dir"
	npm init -y >/dev/null
	npm install "@kitup/sdk@$version" >/dev/null
	check_hosts node --input-type=module -e 'import { loadHostSpec } from "@kitup/sdk"; console.log((await loadHostSpec()).hosts.length)'
}

smoke_rust() {
	dir="$(mktemp -d "$tmp/rust.XXXXXX")"
	cargo init --quiet --bin --name kitup-release-smoke "$dir"
	cd "$dir"
	printf '\nkitup = "=%s"\n' "$version" >> Cargo.toml
	cat > src/main.rs <<'RS'
fn main() {
    let hosts = kitup::load_host_spec(None).expect("load host spec");
    println!("{}", hosts.len());
}
RS
	check_hosts cargo run --quiet
}

smoke_go() {
	dir="$(mktemp -d "$tmp/go.XXXXXX")"
	cd "$dir"
	go mod init kitup-release-smoke >/dev/null
	go get "github.com/lathe-cli/kitup/go@v$version" >/dev/null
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
	dir="$(mktemp -d "$tmp/go-cobra.XXXXXX")"
	cd "$dir"
	go mod init kitup-release-smoke-cobra >/dev/null
	go get "github.com/lathe-cli/kitup/go-cobra@v$version" >/dev/null
	test "$(go list -m -f '{{.Version}}' github.com/lathe-cli/kitup/go)" = "v$version"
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
	dir="$(mktemp -d "$tmp/python.XXXXXX")"
	cd "$dir"
	check_hosts uv run --with "kitup-sdk==$version" python - <<'PY'
from kitup import load_host_spec

print(len(load_host_spec().hosts))
PY
}

retry npm smoke_npm
retry rust smoke_rust
retry go smoke_go
retry go-cobra smoke_go_cobra
retry python smoke_python
