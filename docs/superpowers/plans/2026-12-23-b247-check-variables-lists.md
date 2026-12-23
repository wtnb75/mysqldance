# B-247: `check` の C10、C13、C16

設計書 13.4 の構造の検査を 3 つ足す。C08 は出さない（どの版でも ok）。

1. `naming.Claim`: 出力ファイル名の大文字小文字の衝突の判定。`dump` の `claimFindings` と C10 が同じ関数を呼ぶ。
2. C10（`source/checkstructure.go` の `caseNameFindings`）: `lower_case_table_names` が 1 / 2 ならサーバーの info。0 なら、ダンプと同じ順でスキーマファイルとデータファイルの名前を claim し、衝突を error にする。
3. C13: 条件と文言を `catalog.go` の `largeUnkeyed` / `largeTableMessage` に出し、ダンプの警告と共有する。
4. C16: DB ごとに、基底表の列の `CHARACTER_SET_NAME` / `COLLATION_NAME` を名前順の 1 件の info にする（`dialect.defColumns` を読む。問い合わせは足さない）。
5. README の `check` の表と、設計書 13.4 の C08 の行を直す。
6. 単体テストと統合テスト（`inspect_structure_itest_test.go`）を先に書く。
