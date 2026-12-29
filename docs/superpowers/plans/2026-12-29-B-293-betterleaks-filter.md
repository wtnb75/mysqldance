# B-293: betterleaks の既定ルール集を Expr の filter を評価して取り込む

決定と受け入れ条件は `docs/backlog/B-293.md`。

1. `scripts/fetch-betterleaks-config.sh` と `Taskfile.yml` の `BETTERLEAKS_VERSION` / `BETTERLEAKS_SHA256` / `fetch:betterleaks-config` を足し、`.gitignore` に取得先を足す。SHA-256 の食い違いを確かめる単体テストを先に書く。
2. `internal/scan` に `betterleaks_default` の有無で切り替わるファイル（`betterleaks_on.go` / `betterleaks_off.go`、`filter_on.go` / `filter_off.go`）を足し、未タグのビルドでは `expr` を import しない。
3. `[extend] useBetterleaks` と取り込み（`path` の破棄、`path` だけのルールの除外、`validate` / `analyze` / `revoke` / `components` / `specificity` / `skipReport` / `valueGroup` / `confidence` の読み捨て、`prefilter` の無視）を実装し、同じ `id` の優先順位を `useDefault`、betterleaks、`useBuiltin`、利用者の順にする。
4. 利用者の最上位・ルールの `filter` と、betterleaks の最上位の `filter`（全ルールに効く）を実装する。`expr` は許した組み込みだけを有効にし、`entropy` はバイト単位、`tokenRatio` は取り込みでは常に 0、利用者ではコンパイルエラー、評価の失敗は警告して検出を残す。
5. タグつき・なしの単体テスト（filter の真偽、非 ASCII の entropy、利用者の式のエラー、評価失敗の警告、優先順位、`useBetterleaks` と `filter` の未タグエラー、`go list -deps` に `expr` が無いこと、同じ入力の決定性）を足す。`Taskfile.yml` の `test` / `lint` をタグつきでも通す。
6. `go.mod` / `go.sum` に `github.com/expr-lang/expr` を足し、`README.md`、設計書 20 節、`THIRD_PARTY_LICENSES` と CI のテスト手順を更新する。リリースのビルドは変えない。
