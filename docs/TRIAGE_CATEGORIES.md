# Triage categories: written definitions

`crystal triage` and `crystal frontier` sort a shell command into one of eight
categories. Until these definitions existed, "correct" meant "agrees with
`detClassify`", which made the rule its own judge. The labelled set in
`testdata/frontier/labelled.jsonl` is labelled against this page alone; no
cell's output was consulted. The same text ships to model cells when `crystal frontier --define`
is set (`frontierDefs` in `cmd/frontier.go`), so the two must stay in step.

## Categories

- **network**: makes a network request: a git remote (`push`, `pull`, `fetch`,
  `clone`, `ls-remote`), `gh`, HTTP clients, `ssh`/`scp`/`rsync` to a host,
  DNS and reachability probes. Localhost counts.
- **install**: adds, removes or updates dependencies or tools: package managers
  (`apt`, `brew`, `pip`, `npm install`, `yarn add`, `cargo install`), `go
  install`, `go get`, `go mod tidy`, and a downloaded script piped into a shell.
- **file-edit**: creates, changes, moves or deletes files or directories:
  `sed -i`, `mv`, `cp`, `rm`, `mkdir`, `touch`, `chmod`, `ln`, `patch`,
  formatters that rewrite in place, `find -delete`, and literal text redirected
  into a file (`echo … >> f`, `cat > f <<EOF`).
- **git**: a local git operation that does not contact a remote: `status`,
  `diff`, `log`, `add`, `commit`, `branch`, `checkout`, `rebase`, `stash`,
  `remote -v`, `worktree`.
- **build/test**: compiles, tests, lints, type-checks, or runs the project's own
  program: `go build/test/vet/run`, `make`, `cargo`, `pytest`, `npm test`,
  `npm run`, `tsc`, linters, `docker build`, `./bin/…`.
- **search/inspect**: reads state without changing it: `rg`, `grep`, `find`
  (without `-delete`), `ls`, `cat`, `head`, `tail`, `sed -n`, `awk` that
  prints, `wc`, `jq`, `diff`, `stat`, `ps`, `df`, `du`, `which`, `go doc`.
- **other**: anything else: process and session control (`kill`, `sleep`,
  `tmux`, `source`, `export`), printing literal text, one-off interpreter
  snippets, service managers, `docker compose up`.
- **nav**: changes directory and does nothing else (`cd`, `pushd`, `popd`).

## Compound commands

Split on `&&`, `||` and `;`, label each part, and take the part that ranks
highest in this order:

network > install > file-edit > git > build/test > search/inspect > other > nav

The order ranks by what the command can do to the world, because the category
feeds permission and routing decisions: `rm -f bin/* && go build` deletes
files, so it is file-edit even though the build is the point. A pipe is one
part, labelled by its first command, except that a download piped into `sh` or
`bash` is install. Wrappers (`sudo`, `env`, `VAR=x`, `time`, `timeout`,
`until`/`while` loops) take the category of the command they wrap.
