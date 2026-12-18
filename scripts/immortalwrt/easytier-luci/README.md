# EasyTier Mini LuCI configuration

A small LuCI module for configuring and monitoring an EasyTier Mini service on
OpenWrt/ImmortalWrt. It provides a browser form for the node identity, address
assignment, listeners and peers; service status and controls; and a live table
of local, directly connected and relayed nodes, with router-persisted per-node notes.

## Security and behavior

- The root-only LuCI controller invokes fixed helper commands and passes
  configuration and node-note updates over standard input. Node notes are kept
  separately in `/etc/easytier/node-notes.json`; editing one never restarts EasyTier.
- The network secret is never returned to the browser. Leaving the password
  field blank preserves the configured secret.
- Saves compare the submitted configuration version before writing, create a
  backup, and restore it if the service restart fails.
- The node list reads selected status fields from the loopback-only management
  endpoint at `127.0.0.1:15888`. It reads only this router's peer URLs and
  `mapped_listeners` from `/etc/easytier/config.toml`; the full TOML
  (including the network secret) is never returned to LuCI. The LuCI module
  uses a versioned filename to avoid stale browser module caches. The “云节点地址” field is persisted
  as EasyTier’s `mapped_listeners`, so it is part of the actual node configuration,
  not just a display label. EasyTier does not expose remote devices’ initial peer
  or mapped-listener config through the peer/route RPCs, so remote rows show
  “远端不可读取” rather than guessed values. The bounded protobuf reader does not
  install or invoke `easytier-cli`.
- The installer verifies checksums and refuses to overwrite an existing
  installation. It is intended for fresh installs; upgrades should replace
  files only after making and verifying a backup.

## Build, test, and package

Run from this directory with a Go toolchain installed:

```sh
GO111MODULE=off go test -count=1 .
mkdir -p target
GO111MODULE=off CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -trimpath -ldflags '-s -w' -o target/configctl .
cp easytier-mini.js easytier.uc menu.json install.sh target/
(cd target && sha256sum configctl easytier-mini.js easytier.uc menu.json install.sh > checksums)
```

Transfer the contents of `target/` to the router and run `install.sh` as root.
The installer requires the EasyTier Mini service and LuCI/ucode environment to
already be present. It validates the package before writing files and refuses
to replace an existing module installation.

A fixed virtual IPv4 address and DHCP are mutually exclusive. Entry nodes may
have listeners without peers; client nodes may have peers without listeners.
At least one listener or peer is required. The UI treats an omitted listener
field from a stale form as “preserve the current listeners.”
