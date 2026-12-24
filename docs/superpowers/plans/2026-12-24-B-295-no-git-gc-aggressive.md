# B-295: `git gc` を `--no-git-gc-aggressive` で切り替えられるようにする

項目: `docs/backlog/B-295.md`。

## 変更

- `internal/gitgen/git.go`: `Options.NoGCAggressive` を足す（false が既定 = `--aggressive`）。
- `internal/gitgen/commit.go`: 既定は `git gc -q --aggressive --prune=now`、`NoGCAggressive` のときは `git gc -q --prune=now`。
- `cmd/mysqldance/main.go`: `--no-git-gc-aggressive` を足し、`--git-commit` なしは使い方のエラー。`--help` にフラグと測定値の概要。
- `README.md`: フラグ表と「Cost of `gc`」にフラグと測定値（pack・時間・メモリ）を書く。
- `docs/superpowers/specs/2026-11-27-git-generations.md`: 7.1、7.2 の手順 7、15 節の判断待ちを決定に合わせる。

## テスト

- `internal/gitgen/gc_test.go`: 既定と `NoGCAggressive` で記録される `gc` の引数を確かめる。
- `cmd/mysqldance/git_test.go`: フラグの解釈と、`--git-commit` なしの使い方のエラー。

## 検証

- `task check`
