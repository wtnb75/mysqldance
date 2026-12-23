# B-272: `check` が記号を含む名前で失敗しないようにする

決定と受け入れ条件は `docs/backlog/B-272.md`。

## 変更

1. `internal/source/guard.go`
   - `SELECT` / `SHOW` は、バッククォートの識別子の中身を除いた文に、記号の検査と `lockingSelect` を当てる。
   - 走査は `` ` `` / `'` / `"` の範囲を追う。閉じていない引用符と、文字列の中の `` ` `` と `\` は拒否する。
   - 識別子は空の `` `` `` に置き換える（単語にならず、隣の文字も繋がらない）。
   - `SET` / `START` / `ROLLBACK` は元の文で調べる。
2. `internal/source/checklatin1.go`、`checkunassigned.go`
   - 名前はすべてガードを通るので、届かなくなる `sendable`、`latin1Unsent`、`unassignedUnsent` とその分岐を除く。
3. 文書: 設計書 13.6 と 14 節の該当の記述、`README.md` の `check` の C11 / C12 / C17 と Read-only の段落。

## テスト（先に書く）

- `guard_test.go`: 許可と拒否の追加。
- 既存の「送れない名前」のテストは、件数が出ることを確かめるテストに置き換える。
- 統合テスト（`internal/checkrun`）: 記号を含む DB / 表 / ビュー / 日付の列で、`--target` ごとに C09 の件数が合い、`unknown` が出ない。
