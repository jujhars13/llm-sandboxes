# M0 spikes

Throwaway code and configs behind [docs/m0-findings.md](../../docs/m0-findings.md). Not part of the `sandy` build: `incus-client/` is its own Go module, so `just test` and `just lint` ignore it.

- `incus-client/`: v7 Go client spike. `go run . <running-vm> [new-vm-name]` execs with a fake secret in the env (plain and PTY), pushes and pulls a file, and optionally creates, starts and deletes a second VM. Run `incus monitor --format=json` alongside it to see the env in events.
- `smokescreen/`: the `config.yaml` + `acl.yaml` pair used for the proxy checks (`allow_missing_role: true`, explicit `deny_ranges`).
- `derived-user-data.yaml`: user-data for the "image built from a local image" cloud-init check.
