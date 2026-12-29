# B-298: betterleaks の components・specificity・skipReport・valueGroup と本体との突き合わせ

決定と受け入れ条件は `docs/backlog/B-298.md`。

1. `scripts/fetch-betterleaks-rules.sh` と `Taskfile.yml` の `BETTERLEAKS_RULES_SHA256` / `fetch:betterleaks-rules` を足し、`.gitignore` に取得先のテスト入力を足す。betterleaks `v2.0.3` のソース tarball を固定した SHA-256 で取得し、`rules/` の `rulebuilder` のテスト入力（`rules/` の `config.RuleTest` 2507 件）を `internal/scan/betterleaks/tests.json` へ書き出す。SHA-256 の食い違いを確かめる単体テストを先に書く。
2. `internal/scan` の `rule` と `parse` を広げ、betterleaks の既定ルール集に限り `components`・`specificity`・`skipReport`・`valueGroup` を保持する。利用者ファイルでの 4 キーのエラーは変えない。
3. 検出を内部の finding の列にしてから、betterleaks と同じく部品の組（`within` の行・桁の窓、`optional`、必須の欠落で本体を捨てる）、`skipReport` の単独報告の抑止、`specificity` の重なり・包含・優劣による抑制を適用する。`valueGroup` は 1 始まりのグループ、0/未指定は最初の非空グループで、無ければ一致全体。betterleaks の既定ルールでは一致の前後の改行もトリムする。利用者ルールの `secretGroup` の動きは変えない。
4. タグつき・なしの単体テストを足す: 4 機能それぞれの意味、既存の利用者キーのエラー、タグなしビルドの動き。`task check` がタグなし・`gitleaks_default`・両タグで通ることを確かめる。
5. `scripts/gen-betterleaks-expectations.sh` を足す。betterleaks 2.0.3 のバイナリで、既定設定から取込時に落とす `path` と `prefilter` を除いた設定と `--max-decode-depth=0`・`--no-allow-signatures` を使い、取得したテスト入力を走査した期待値（入力のテスト名ごとのルール ID と秘密値）を `internal/scan/betterleaks/expected.json` に書き、コミットする。ファイルに版と生成手順を書く。
6. `betterleaks_default` タグのテストで、取得した入力と期待値ファイルを比べる。順序に依存しない「ルール ID と秘密値」の集合で比べ、理由を付けた既知の違いの一覧にある差だけを許す。一覧にない差は失敗にする。betterleaks バイナリなしで `task check` の中で動くよう、生成はテストの外に置く。
7. `README.md` の「The betterleaks rules (experimental)」と設計書 20.8（20.8.8 を含む）を、4 機能の実装と残る違い、期待値の版と作り方に合わせる。`Taskfile.yml` のコメントと CI の取得手順も合わせる。`task check` を通す。
