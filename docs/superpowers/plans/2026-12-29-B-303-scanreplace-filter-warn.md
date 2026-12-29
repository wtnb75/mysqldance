# B-303: マスク: `scan_replace` 経由の `filter` 評価失敗で WARN が出るようにロガーを渡す

決定と受け入れ条件は `docs/backlog/B-303.md`。

1. `internal/mask` の `Rules.Resolve` に省略可能なロガー引数を足す（省略または nil なら警告を出さない）。変換を実行しない呼び出し元（`Validate`、`Coverage`、`Quasi`、`scanrun` の下書き）は渡さない。
2. `Resolve` で受け取ったロガーを、ルール ID と `filter` の種別（`global` / `rule`）ごとに 1 回だけ WARN を通す `slog.Handler` で包む。並列の読み出しでも 1 回にするため状態は `sync.Map` に持つ。`internal/scan` の警告の出し方は変えない。
3. 包んだロガーを `BuildContext` の非公開フィールドに載せて `scan_replace` に渡し、`scan.Config.WithLogger` で設定する（キャッシュした `*scan.Config` は変えず、コピーに設定する）。
4. `dump`（`resolveMask`）、`mask-value`（`Execute`）、`mask-preview`（`Execute`）がそれぞれのロガーを渡す。`mask-value` と `mask-preview` は、サーバーなしで `Execute` を通しで試せるよう、スナップショットを開く関数をパッケージ変数にする。
5. テストを先に書く。`betterleaks_default` タグつきのビルドで、`scan_replace` の `filter` 評価失敗が検出を残したままルール ID と種別を含み値を含まない WARN を出すこと、同じルール ID と種別の WARN が複数の行・表・並列実行で 1 回だけであること、ロガーの有無で出力と使用状況が変わらないこと、`dump`・`mask-value`・`mask-preview` の各経路で WARN が出ることを確かめる。
6. `README.md` の「Filter expressions (`filter`)」を、`scan_replace` では 1 回だけ出ること、`scan` では評価の失敗ごとに出ることを含めて実装と合わせる。
7. `task check` と `task test:integration` を通す。
