# B-232: `scan_replace` の設定を `Resolve` の間だけ使い回す

## 方針

- `Rules.Resolve` の呼び出しごとにキャッシュ (`scanConfigs`) を 1 つ作り、`ruleSite` / `BuildContext` で `scan_replace` に渡す。呼び出しをまたいで残さない。
- キー: ファイルはシンボリックリンクを解決した絶対パス (引くためだけに使い、読むパスは変えない)。組み込みは指定順のままの並び。
- 成功した読み込みだけを持つ。失敗は列ごとに今までどおり報告する。
- `BuildContext` にキャッシュが無いとき (パッケージ外からの利用) は直接読む。
- `*scan.Config` は読み込み後に書き換えないので、ロックなしで共有する。

## 変更

- `internal/mask/scanreplace.go`: キャッシュ
- `internal/mask/transform.go`: `BuildContext` の非公開フィールド
- `internal/mask/validate.go`: `Resolve` でキャッシュを作る
- `internal/mask/scanconfigs_test.go`: 読み込み回数、次の `Resolve` の再読み込み、並行利用
