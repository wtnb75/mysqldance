# Review decisions

`impl-backlog` のコードレビューで**却下した指摘**の台帳。同じ指摘が再び出たとき、再検討せずにこの台帳で判断するために残す。受け入れた指摘（コードを直したもの）は書かない。

- **書くもの**: 仕様・設計の決定や、コードの挙動の確認（テスト、仕様の根拠）を理由に却下した指摘。
- **書かないもの**: 好みの問題（名前、書き方、メッセージの文面など、`CLAUDE.md` や linter の規約にない提案）だけで却下した指摘。PR の本文に残す。
- **読み方**: 全文を読まない。対象のファイル名や関数名で `rg -n -A 5 '<名前>' docs/review-decisions.md` を実行し、当たった項目だけを読む。

## 書き方

```markdown
## R-B149-1 指摘の要旨（1行）
- 対象: path/to/file.go の関数名やパターン
- 指摘: レビューが何を問題としたか
- 却下の理由: なぜ問題ではないか。再現テストや仕様（設計書の節、確定した仕様）への参照を含める
- 初出: B-149（項目の ID だけを書く。PR の番号は書かない。PR を作るまで決まらず、番号だけの commit が要るため。バックログ外のレビューは `-`）
- 再出: 回数（同じ指摘が再び出るたびに増やす）
```

- ID は `R-<出どころ>-<枝番>`。一度付けた ID は変えない（コードのコメントから参照される）。
  - 出どころは、バックログの項目なら `B149`（`B-149` のハイフンを除く）、バックログ外（`/code-review` の単独実行など）なら作業した日の `D20261201`。
  - 枝番は 1 から。台帳にある同じ出どころの最大の枝番 + 1。台帳全体の最大値は見ない（並行する PR が同じ番号を取るため）。
  - `R-001`〜`R-300` は連番だった頃の ID。そのまま残す。新しい ID はこの形式にする。
  - 重複は `scripts/ledger_ids.py`（`task check` に含まれる）が検出する。ブランチが分かれている間は検出できず、マージ後の `main` で失敗する。その場合は、後から入った項目の ID を振り直す（参照している箇所も直す）。
- 完了した項目の本文は `BACKLOG.md` から `docs/backlog-done.md` に移した。「却下の理由」が「B-NNN の確定した仕様・前提・受け入れ条件」を参照していて、その項目が完了済みなら、`docs/backlog-done.md` にある。既存の項目の書き換えはしない。
- 対象のコードが変わって理由が当てはまらなくなったら、項目を見直して更新または削除する。
- 再出が 1 以上の項目は、指摘された箇所に理由のコメント（英語）が足りていない。コメントを足す。
- B-049 で `internal/source/source.go` を分けた。「対象」に `source.go` とある項目の関数は、次のファイルにある。接続・ロック・スナップショット（`Open`、`start`、`startParallel`、`lockGlobal`、`pingWithin`、`Use`、`use`、`checkDatabases`、`firstNonInnoDB`、`Close`）は `connect.go`、カタログ（`Tables`、`checkTableType`、`catalogTypeName(s)`、`tableColumns`）は `catalog.go`、行の読み出し（`Rows`、`EachRow`）は `rows.go`、型（`TableInfo`、`Snapshot`）は `source.go`。対象の書き換えはしない。

## 却下した指摘

## R-001 既定の `--ssl-mode=preferred` は証明書を検証せず、ダウングレードや既存利用の失敗がありうる
- 対象: internal/source/tls.go の tlsConfig（preferred）
- 指摘: 既定が平文から証明書検証なしの TLS に変わり、能動的な中間者にダウングレードされる。TLS 1.2 未満のサーバーでは失敗する。
- 却下の理由: 既定を `preferred` にするのは B-012 の仕様確定でユーザーが選んだ（mysql クライアントと同じ）。ダウングレードされうることは README の TLS 節に明記している（盗聴対策のみ）。MySQL 8.0 / 8.4 は TLS 1.2 以上に対応し、統合テストで確認済み。検証が要る利用者は `verify-ca` / `verify-identity` を選ぶ。
- 初出: B-012
- 再出: 0

## R-002 `required` に `--ssl-ca` を付けると `verify-ca` と同じになる
- 対象: internal/source/tls.go の tlsConfig（`mode == SSLVerifyCA || roots != nil`）
- 指摘: `required` + CA が `verify-ca` の別名になり、モードを区別できない。
- 却下の理由: 確定した仕様そのもの（「`required` は検証しないが、`--ssl-ca` を指定したときは CA で検証する」）。CA を渡したのに検証しない方が「黙って落とす」ことになる。README に記載済み。
- 初出: B-012
- 再出: 0

## R-003 `verifyChain` のエラーに文脈が付かない
- 対象: internal/source/tls.go の verifyChain
- 指摘: 検証失敗のエラーが x509 の素のメッセージで、どの設定で失敗したか分かりにくい。期限切れや中間 CA のテストがない。
- 却下の理由: 失敗はエラーとして必ず返り、握りつぶされない（不変条件は満たす）。メッセージの好みの問題。検証ロジックは標準の `x509.Verify` で、信頼できる CA / 別の CA / 証明書なしをテスト済み。
- 初出: B-012
- 再出: 0

## R-004 `--ssl-ca` の不備が `Open` まで分からず、処理開始後に失敗する
- 対象: internal/source/source.go の Open / internal/dump/dump.go の dumpDB
- 指摘: CA ファイルの不備が、dump が作業を始めた後に見つかる。
- 却下の理由: `dumpDB` は最初に `source.Open` を呼び、古いファイルの削除はその後。設定の誤りは 1 つ目の DB の `Open` で、削除の前に失敗する。モードと CA の組み合わせはフラグ解析時に `ValidateSSL` で先に弾いている。
- 初出: B-012
- 再出: 1（CA を DB ごとに読み直す点として再出。source.go の Open にコメントを足した）

## R-005 `--ssl-mode` が大文字や `VERIFY_CA` を受け付けない
- 対象: cmd/mysqldance/main.go の `--ssl-mode`
- 指摘: mysql クライアントは大文字・アンダースコアを受け付けるが、このツールは小文字のハイフン形式のみ。
- 却下の理由: 不正な値は使い方のエラーとして明示的に拒否され、黙って別の動作にはならない。好みの問題で、`CLAUDE.md` に規約はない。README は小文字の値を列挙している。
- 初出: B-012
- 再出: 0

## R-006 `preferred` の TLS 1.2 下限で、古い TLS しか話せないサーバーへの接続が失敗する
- 対象: internal/source/tls.go の tlsConfig（`MinVersion: tls.VersionTLS12`）
- 指摘: TLS 1.0/1.1 しか使えないサーバーで、以前は平文で繋がったものがハンドシェイク失敗になる。
- 却下の理由: 対象は MySQL 8.0 系以降（CLAUDE.md）で、8.0.28 以降は TLS 1.0/1.1 が無効。Go のクライアント既定の下限も TLS 1.2 で、明示は既定と同じ。失敗は黙って落とさずエラーになり、`--ssl-mode disabled` で従来の動作に戻せる（README に記載）。
- 初出: B-012
- 再出: 0

## R-007 カタログ（DDL）はスナップショットの対象外なので、複数 DB では不整合の窓が広がる
- 対象: internal/source/source.go の Use
- 指摘: 行は共有スナップショットから読むが、`information_schema` と `SHOW CREATE` は最新の定義を返す。後ろの DB の DDL が、長い読み出しの間に混ざりうる。
- 却下の理由: MVCC がカタログに効かないのは MySQL の仕様で、1 DB のときから同じ（B-003 の確定した前提に明記。README の Reads 節にも書いた）。DDL を止めるには `FLUSH TABLES WITH READ LOCK` などが要り、B-005 の範囲。
- 初出: B-003
- 再出: 0

## R-008 `Run` が先頭の DB だけ `Open` し、接続エラーが `database "X"` 付きになる
- 対象: internal/dump/dump.go の Run
- 指摘: 接続や TLS のエラーに DB 名が付いて紛らわしい。先頭の DB の特別扱いが不格好。
- 却下の理由: エラーは握りつぶされず、従来も `Run` が DB 名を付けていた（挙動は変わらない）。`Open` が最初の DB の存在確認まで行うのは既存の契約。好みの問題。
- 初出: B-003
- 再出: 1（B-056 で全 DB の確認を `Open` に移したとき、接頭辞が付かない点として再出。dump.go の Open のエラー処理にコメントを足した）

## R-009 `Use` の失敗後の状態、大文字小文字の照合、`start` 失敗時の `sql.DB` の解放
- 対象: internal/source/source.go の Use / start
- 指摘: `Use` が失敗しても前の DB のままで、呼び出し側が無視すると別の DB を読む。SCHEMATA の完全一致は `lower_case_table_names` で不一致になりうる。`start` が `sdb` を閉じない。
- 却下の理由: `Run` は `Use` のエラーで中止し、続行する経路がない（推測のシナリオ）。完全一致の照合は B-003 以前からの挙動で、不一致は「見つからない」エラーになり黙って落とさない。`start` の失敗時は `Open` が `sdb.Close()` を呼ぶ（source.go の Open）。
- 初出: B-003
- 再出: 0

## R-010 `TestUseReadsSameSnapshot` が遅延スナップショットへの退行を捕まえない
- 対象: internal/source/use_test.go
- 指摘: `BEGIN` に変わっても、先に読んだ DB の分しか検証できない。
- 却下の理由: テストは 2 つ目の DB に、スナップショット開始後・最初の読み出し前に行を足して、見えないことを確かめている。2 つ目の DB は `Use` 時点まで一度も読まれていないので、遅延スナップショットなら失敗する。
- 初出: B-003
- 再出: 0

## R-011 テストの `USE` と次の `INSERT` がプール上の別の接続で動きうる
- 対象: internal/dump/dump_test.go の TestFailureInLaterDatabaseKeepsEarlierOnes
- 指摘: `e.exec` が接続プールを使うので、`USE` の状態が次の文に引き継がれない。
- 却下の理由: `e.admin` は `newEnv` で `db.Conn` により固定した 1 本の接続で、プールではない。既存のテストも同じ書き方をしている。
- 初出: B-004
- 再出: 1（B-043: internal/dump/jobs_determinism_test.go の jobsFixture。理由のコメントを足した）

## R-012 同じ出力先への並行実行で、一時ファイルの掃除と名前が衝突する
- 対象: internal/dump/dump.go の sweepTemps / stage.create
- 指摘: 実行 A の一時ファイルを実行 B が掃除する。名前は実行ごとに一意でない。
- 却下の理由: 【見直し済み: B-138 で受け入れた】当初は並行実行を対象外としたが、cron の間隔より 1 回のダンプが長引くだけで起き、A が終了コード 0 で B の書きかけを最終名に置きうるため、出力ディレクトリの排他ロック（`.mysqldance.lock`、internal/dump/lock.go）で 2 つ目の実行を、出力先のファイルに触る前に拒否する。ロックの効かないファイルシステム（NFS など）では、守られないか、ロックの呼び出しのエラーで失敗する（保証しない）。ロックは `source.Open` の後に取る（確定した仕様の順序）ので、負けた実行も読み出し側のスナップショットは開始する。ロックファイルの権限（0o644）や、同名の symlink・FIFO は、R-013 と同じ理由で扱わない。
- 初出: B-004
- 再出: 0

## R-013 一時ファイルの名前に symlink やディレクトリがあると掃除されず、作成が失敗する
- 対象: internal/dump/dump.go の sweepTemps
- 指摘: 通常ファイル以外の `.mysqldance-NNNN.tmp` は消されず、`O_EXCL` の作成が「file exists」で失敗する。
- 却下の理由: 失敗はエラーとして返り、黙って落とさない。symlink を辿って消す・書くことはしない（削除の安全側）。実害のある利用の筋道がない。B-138 以降も同じ（並行実行はロックで拒否されるので、この名前の衝突は他のプロセスが同じ名前を置いたときだけ起きる）。
- 初出: B-004
- 再出: 0

## R-014 確定後の stale 削除の失敗で、新旧が混在する
- 対象: internal/dump/dump.go の Run（removeStale）
- 指摘: リネームの後に削除が失敗すると、新しいファイルと古い stale ファイルが残る。
- 却下の理由: 確定中の失敗として確定した仕様と README の Failure handling に記載済み。複数ファイルのアトミックな更新はファイルシステムにない。
- 初出: B-004
- 再出: 0

## R-015 確定中（リネーム・削除）の Ctrl-C を無視する
- 対象: internal/dump/dump.go の Run（確定の直前の ctx.Err() が最後の確認）
- 指摘: 確定の間は中断できず、ファイルが多いと長引く。
- 却下の理由: 確定を途中で止めると新旧が混在するので、止めないのが確定した仕様（BACKLOG の B-004 の前提）。確定はリネームと削除だけで、読み出しや書き込みはない。
- 初出: B-004
- 再出: 0

## R-016 ロックの要否を判断した後にテーブルが非 InnoDB になると、ダンプが失敗する（TOCTOU）
- 対象: internal/source/source.go の start（firstNonInnoDB）と Tables の `!s.locked` の検査
- 指摘: 判断とロックの間に非 InnoDB のテーブルができると、偽の失敗になる。
- 却下の理由: 失敗は必ずエラーとして返り、黙って非一貫にはならない（不変条件を満たす）。MySQL 8 のデータディクショナリはスナップショットの下で読まれるため、実際にはそのテーブルは見えない（TestNonInnoDBTableWithoutLock のコメント）。再実行か `--no-lock` で回避できる。
- 初出: B-005
- 再出: 0

## R-017 ENGINE が NULL のテーブルや DB 名の大文字小文字で、ロックの判断を外す
- 対象: internal/source/source.go の firstNonInnoDB
- 指摘: ENGINE が NULL の基本テーブルは `<>` で除かれ、IN の比較も大文字小文字に影響されうる。
- 却下の理由: 壊れたテーブルは Tables がエラーにする。DB 名の比較は `Use`（SCHEMATA の完全一致）と同じ規則で、判断と読み出しで食い違わない。失敗のシナリオを再現できない。
- 初出: B-005
- 再出: 0

## R-018 既定でロックを取るため、RELOAD 権限が無いアカウントの既存の運用が失敗する
- 対象: internal/source/source.go の start（FLUSH TABLES WITH READ LOCK）
- 指摘: 以前は警告して続行したのが、エラーになる。
- 却下の理由: B-005 の仕様確定でユーザーが選んだ（非 InnoDB があるとき自動でロックし、取れなければエラー。回避は `--no-lock`）。黙って非一貫にしない不変条件に沿う。README に記載済み。
- 初出: B-005
- 再出: 0

## R-019 `Use` で `Open` に渡していない DB を読むと、非 InnoDB のテーブルでエラーになる
- 対象: internal/source/source.go の Open の契約と Tables の検査
- 指摘: 契約（dbs に全 DB を渡す）がコメントだけで保証されていない。
- 却下の理由: 呼び出し元は dump.Run だけで、全 DB を渡している。誤用してもエラーで止まり、黙って非一貫にはならない。
- 初出: B-005
- 再出: 0

## R-020 FTWRL 後の失敗経路で、ロックを明示的に解除しない
- 対象: internal/source/source.go の start のエラー経路
- 指摘: `conn.Close()` はプールに返すだけで、ロックが残りうる。
- 却下の理由: `Open` は失敗時に `sdb.Close()` で全接続を閉じ、接続の終了でロックは解除される。`start` を使うのは `Open` と同じパッケージのテストだけ。
- 初出: B-005
- 再出: 0

## R-021 dump の TestRoundTrip がロックの取得を確かめない
- 対象: internal/dump/dump_test.go の TestRoundTrip
- 指摘: ロックが退行しても、警告が出ないことだけを見るので通る。
- 却下の理由: ロックの取得と解除は internal/source/lock_test.go（TestLockHeldForNonInnoDB ほか）が、他接続の書き込みが待たされることで確かめている。dump 層は DB の一覧を Open に渡すだけ。
- 初出: B-005
- 再出: 0

## R-022 確定済みのダンプでも、`Close` の ROLLBACK のタイムアウトで終了コード 1 になる
- 対象: internal/source/source.go の Close / internal/dump/dump.go の Run（`snap.Close()` を errors.Join する）
- 指摘: 出力が確定した後にサーバーが止まると、ROLLBACK のタイムアウトで失敗として報告される。
- 却下の理由: `Close` のエラーを Run のエラーに含めるのは B-014 以前からの挙動（接続が切れていれば ROLLBACK は元から失敗していた）。変わったのは、待ち続けずにタイムアウトで返す点だけ。ロックやトランザクションの後始末に失敗したことを黙って成功にしない（不変条件）。READMEの「どの失敗でも終了コード 1」とも一致する。
- 初出: B-014
- 再出: 0

## R-023 SIGTERM から終了コード 1・一時ファイルの削除までを通しで確かめるテストがない
- 対象: cmd/mysqldance/signal_unix_test.go
- 指摘: テストは `notifyContext` が ctx を閉じることしか確かめていない。
- 却下の理由: SIGINT と SIGTERM は同じ ctx に流れ、その先の経路は SIGINT のときと同一。ctx の中断で古いファイルを残し一時ファイルを消すことは dump の TestCancelKeepsPreviousDump が確かめている。終了コード 1 は `run` が `dump.Run` のエラーを返すだけの分岐。経路が分かれる点（シグナルから ctx）を新しいテストで押さえた。
- 初出: B-014
- 再出: 0

## R-024 `closeTimeout` の書き換えがテスト間で競合し、MySQL なしの単体テストでは検証されない
- 対象: internal/source/close_test.go の TestCloseTimesOutWhenServerStalls
- 指摘: パッケージ変数を同期なしで書き換える。MySQL が無いと skip される。
- 却下の理由: このパッケージのテストに `t.Parallel` はなく、競合する読み手がいない。統合テストが `task test:integration` と CI で 8.0 / 8.4 に対して実行される。ハンドシェイクを偽装する単体テストは、得るものに対して重い（好みの問題）。
- 初出: B-014
- 再出: 0

## R-025 ROLLBACK の中断後、`conn.Close()` / `db.Close()` が待ち続けうる
- 対象: internal/source/source.go の Close
- 指摘: 上限は `ExecContext` にしか掛かっておらず、後続の Close が長引く可能性がある。
- 却下の理由: 推測。ドライバーは接続を閉じるときにソケットを閉じるだけで、応答を待たない。サーバーが応答しない状態を再現する統合テスト（TestCloseTimesOutWhenServerStalls）で、`Close` 全体が約 0.35 秒（上限 0.3 秒）で返ることを確認している。
- 初出: B-014
- 再出: 0

## R-026 テーブルが 1 ファイルから 2 ファイル以上になると、ファイル名が変わって全体が書き換わる
- 対象: internal/dump/dump.go の dumpDB（`naming.DataFileParts`）
- 指摘: 1 ファイルのときは番号なし、2 ファイル以上は番号付きなので、境界が 1 つ増えるとファイル名が変わる。
- 却下の理由: B-009 の仕様確定でユーザーが選んだ（「番号なし」。1 ファイルのときは従来の名前を保つ）。README の「Splitting large tables」に、成長でファイル名が変わることを明記した。
- 初出: B-009
- 再出: 0

## R-027 ファイルの大きさが幾何分布になり、上限がない（`--rows-per-file` は平均）
- 対象: internal/datafile/datafile.go の Split
- 指摘: 小さいファイルや平均の数倍のファイルができる。
- 却下の理由: 内容で区切る方式（設計書 4.2 節の INSERT と同じ。差分の局所性の不変条件）の性質で、仕様確定でも「平均行数」とした。上限を付けると、位置で区切ることになり局所性を失う。README とフラグの説明に「平均」と書いている。
- 初出: B-009
- 再出: 0

## R-028 キーのないテーブルのハッシュが `strings.Join(row, ",")` で、曖昧な連結になる
- 対象: internal/datafile/datafile.go の keyHash
- 指摘: `('a,b','c')` と `('a','b,c')` が同じ文字列になる。
- 却下の理由: ハッシュは境界の位置を決めるだけで、衝突しても出力の内容や復元には影響しない。決定性（同じデータなら同じバイト列）は保たれる。失敗のシナリオを示せない。
- 初出: B-009
- 再出: 0

## R-029 分割後のファイル名が 255 バイトを超える、または大文字小文字で衝突するのが、書き出しの途中で分かる
- 対象: internal/dump/dump.go の dumpDB（分割後の `claim`）
- 指摘: ファイル名の検査が、行を読んだ後になる。行数によって成否が変わる。
- 却下の理由: エラーとして必ず返り、確定（commit）の前なので出力先は変わらない（黙って落とさない。README の Failure handling どおり）。部分名はテーブル名のエスケープに `.` が含まれないため、他のテーブルのファイル名とは衝突しない。
- 初出: B-009
- 再出: 0

## R-030 `--rows-per-file` はメモリを減らさず、一時ファイルでディスクも使う
- 対象: internal/dump/dump.go の dumpDB / cmd/mysqldance/main.go のフラグ
- 指摘: 全行をメモリに読むのは変わらない。
- 却下の理由: この項目の範囲はファイル分割で、ストリーム化は B-044。README の Limitations に「分割してもテーブルの全行をメモリに読む」と明記した。
- 初出: B-009
- 再出: 0

## R-031 `keyColumns` が、キーの列が行に無いとき黙って行全体のハッシュに切り替える
- 対象: internal/dump/dump.go の keyColumns
- 指摘: 列名の不一致で、非キー列の更新が境界を動かしうる。
- 却下の理由: `OrderBy` と `Columns` は同じカタログから読むので、名前の不一致は起きない。行に無いのは生成列がキーに含まれるときだけで、関数のコメントに書いた。この場合も出力は決定的で、失敗にはならない（再現できない推測）。
- 初出: B-009
- 再出: 0

## R-032 `--rows-per-file 1` のような小さい値に下限や警告がない
- 対象: cmd/mysqldance/main.go の `--rows-per-file`
- 指摘: 行ごとに 1 ファイルになり、遅く大量のファイルができる。
- 却下の理由: 利用者が明示的に選ぶ値で、動作は仕様どおり。下限を決めるのは好みの問題で、CLAUDE.md に規約はない。
- 初出: B-009
- 再出: 0

## R-033 1 ファイルと複数ファイルの切り替え、部分名の衝突の統合テストがない
- 対象: internal/dump/dump_test.go の TestSplitLargeTable
- 指摘: 名前の切り替えと衝突の経路が未検証。
- 却下の理由: 切り替えは、分割ありから分割なしへ戻して古い番号付きファイルが消えることを同じテストで確かめている（`small` と `empty_t` は番号なしのまま）。部分名の衝突は、エスケープ後の名前に `.` が含まれないため起きない（R-029）。
- 初出: B-009
- 再出: 0

## R-034 `--dir-mode` が親ディレクトリと既存ディレクトリに効かないことを警告しない
- 対象: internal/dump/dump.go の prepareOutDir
- 指摘: `-o a/b/out` では `a` と `a/b` が 0755 で作られ、既存の出力ディレクトリには何も適用されないのに、警告が出ない。
- 却下の理由: 「既存の出力ディレクトリのモードは変えない」は B-013 の受け入れ条件で、親に適用しない範囲も README の `--dir-mode` の行に明記している。警告を足すかは好みの問題で、失敗のシナリオ（データの破損・欠落、決定性）に当たらない。
- 初出: B-013
- 再出: 0

## R-035 `0` を「未指定」の印に使っている（`FileMode` / `DirMode` / `stage.mode`）
- 対象: internal/dump/dump.go の Options、stage.create の `cmp.Or(s.mode, 0o666)`
- 指摘: `0` を「権限なし」の意味で設定した呼び出し側が、黙って既定値になる。
- 却下の理由: フラグ側は `--file-mode 0` / `--dir-mode 0` を所有者の権限が足りないとして拒否する（parseMode、main_test.go の usage エラー）ので、`0` が実際に渡ることはない。内部の `Options` を使うのはこのコマンドだけで、型のコメントに `0` の意味を書いている。
- 初出: B-013
- 再出: 0

## R-036 `--file-mode 0400` のように所有者が書けないモードを受け付ける
- 対象: cmd/mysqldance/main.go の parseMode
- 指摘: 所有者が書けないファイルができ、後で `git clean` などが失敗しうる。
- 却下の理由: 利用者が明示的に選ぶ設定で、ツールの動作に影響しない。出力は一時ファイルへ書いて rename で置き換えるので、読み取り専用のファイルがあっても再実行は成功する（統合テストの TestOutputModes は 0600 で確認）。`git clean` はファイルのモードではなくディレクトリの書き込み権限で決まる。
- 初出: B-013
- 再出: 0

## R-037 `QuoteIdent` を値のリテラル化の `sqlvalue` に置くのは責務が違う（`naming` に置くべき）
- 対象: internal/sqlvalue/sqlvalue.go の QuoteIdent
- 指摘: `sqlvalue` は値のリテラル化のパッケージなので、識別子のクォートは別の場所が適切。
- 却下の理由: 失敗のシナリオがなく、好みの問題。`naming` はファイル名のスキームとエスケープで、SQL のクォートとは無関係。`sqlvalue` は「SQL の字句を作る」leaf パッケージで、`source`・`datafile`・`schemafile` の全てが既に（または問題なく）依存できる。新しいパッケージは 1 関数のために過剰。
- 初出: B-020
- 再出: 0

## R-038 B-020 の受け入れ条件「テストを 1 か所に集める」が一部しか満たされていない
- 対象: BACKLOG.md の B-020
- 指摘: 統合テストなどにバッククォートの名前のテストが残っている。
- 却下の理由: `quoteIdent` 自体のテストは `sqlvalue.TestQuoteIdent` に集めた（`rg quoteIdent` の結果は 0 件）。`datafile`・`schemafile`・`dump` に残るバッククォートのテストは、ヘッダや DDL の出力全体を確かめるもので、関数の単体テストではない。
- 初出: B-020
- 再出: 0

## R-039 `Use` の後に前の DB の `TableInfo` で `Rows` を呼ぶと、古い列・型で読む
- 対象: internal/source/source.go の Rows / Tables
- 指摘: `Tables` と `Rows` が呼び出し順の約束に依存し、DB を切り替えると `TableInfo` が古くなる。
- 却下の理由: `Rows` の列は B-021 より前から `TableInfo.Columns` を使っていて、新しく生じた危険ではない。呼び出し元は `dump.Run` だけで、DB ごとに `Tables` の直後に `Rows` を呼ぶ。B-021 は `Snapshot` の隠れた状態を除くことが目的で、値は戻り値と `TableInfo` で渡すようになった。`Rows` のコメントに「`t` は現在の DB の `Tables` の結果」と書いた。
- 初出: B-021
- 再出: 0

## R-040 `TestUseResetsPerDatabaseState` が、キャッシュの漏れという目的を失った
- 対象: internal/source/use_test.go の TestUseResetsPerDatabaseState
- 指摘: キャッシュが無くなったので、テストは `Use` が DB を切り替えることしか確かめない。
- 却下の理由: 好みの問題で、失敗のシナリオがない。同名のテーブルを持つ 2 つの DB を切り替えて、それぞれの内容が読めることを確かめる価値は残る。コメントは実態に合わせて直した。
- 初出: B-021
- 再出: 0

## R-041 テストのヘルパーが `Tables` を何度も呼び、カタログの読み出しを繰り返す
- 対象: internal/source/itest_test.go の tableByName / warningsOf
- 指摘: ヘルパーごとに `Tables` が全テーブルの `SHOW CREATE` などを実行する。
- 却下の理由: 増えるのはテストの実行時間だけで、本番のコードは DB ごとに `Tables` を 1 回しか呼ばない（dump.go）。ヘルパーを共通化する利点が小さい（好みの問題）。
- 初出: B-021
- 再出: 0

## R-042 goreleaser の `before` で `go mod tidy` を実行すると、リポジトリを書き換えうる
- 対象: .goreleaser.yaml の `before.hooks`
- 指摘: go.mod / go.sum が整っていないと追跡中のファイルが変わり、リリースが git の dirty 検査で失敗する。ネットワークも要る。
- 却下の理由: B-032 の仕様で `before` に `go mod tidy` を置くと決まっている（`mcprt` に倣う）。失敗するときはリリースが止まるだけで、黙って壊れた成果物は出ない。整っていない状態は CI での検査で防ぐもので、この項目の範囲外。
- 初出: B-032
- 再出: 0

## R-043 アーカイブに LICENSE が入らない可能性がある
- 対象: .goreleaser.yaml の `archives`
- 指摘: `files` を指定しておらず、LICENSE が無いリポジトリでは、ライセンスなしで配布される。
- 却下の理由: 【見直し済み: B-139 で受け入れた】当初は、リポジトリに LICENSE が無いことと設定ファイルの欠陥は別の話として却下したが、LICENSE が無いままバイナリとイメージを配布している状態そのものが問題だった。B-139 で MIT の LICENSE を置き、README に `## License` 節を足した。アーカイブは goreleaser の既定の glob（`LICENSE*`）で LICENSE を含む（`goreleaser release --snapshot` で確認した）。イメージは glob の対象でないので、`dockers_v2` の `extra_files` と Dockerfile の `COPY` で `/licenses/mysqldance/LICENSE` に入れる。
- 初出: B-032
- 再出: 0

## R-044 型付きの行とリテラルの行が同時にメモリにあり、ピークが増える
- 対象: internal/dump/dump.go の dumpDB（`sqlvalue.Literals` の呼び出し）
- 指摘: `rows`（`[][]sqlvalue.Value`）と `literals`（`[][]string`）が表ごとに同時に生きる。
- 却下の理由: `Rows` は表全体をメモリに載せる設計で、これは MVP から変わらない。表全体を載せない行ストリーム化は B-044（キーのあるテーブル）と B-045（キーのないテーブル）の範囲で、B-033 の範囲外。出力のバイト列は変わらず、失敗のシナリオ（具体的な OOM の閾値）も示せない。
- 初出: B-033
- 再出: 1（B-034: `DataParts` の `Part` がリテラルを持つ。`internal/writer/mysql.go` の `DataParts` にコメントを足した）

## R-045 キーのない表で、並べ替えキーの作成と dump で、リテラル化が 2 回走る
- 対象: internal/source/source.go の Rows（キーなしの並べ替え）
- 指摘: 並べ替えのキーを作るときと、dump が書き出す前に、同じセルを 2 回リテラル化する。
- 却下の理由: 処理が 2 倍になるだけで、出力・決定性・差分の局所性に影響しない。B-033 の目的は、型付きの値を返し、リテラル化を `sqlvalue` に残すこと。キーのない表の外部ソート（B-045）で並べ替えの方式ごと変わるので、ここでキャッシュを足すと捨てるコードが増える。測定した性能の問題も示せない。
- 初出: B-033
- 再出: 2（B-044: `EachRow` のキーなしの経路。`source.go` のコメントに R-045 を書いてある。B-045: 外部ソートにした後も、キー作成と行の直列化で 2 回リテラル化・割り当てが走るという指摘。`rowcodec.go` の `appendSortKey` にコメントを足した）

## R-046 `NewValue` がセルごとにバイト列をコピーする
- 対象: internal/sqlvalue/sqlvalue.go の NewValue
- 指摘: コピーのために確保が増え、GC の負荷が上がる。
- 却下の理由: `sql.RawBytes` のバッファは次の `Scan` で上書きされるので、行を持ち越す型付きの値にはコピーが必須（`TestNewValueCopiesRaw`）。コピーを省くと値が壊れる（データの破損）。代案の「`[]byte` に Scan する」も、結局ドライバが 1 回コピーするので、確保の数は同じ。
- 初出: B-033
- 再出: 0

## R-047 `Value` のゼロ値が NULL ではなく空文字列になる
- 対象: internal/sqlvalue/sqlvalue.go の Value
- 指摘: `Value{}` は `''` にリテラル化され、設定し忘れたセルが黙って空文字列で書かれる。
- 却下の理由: `Value` のフィールドは非公開で、`NewValue` 以外では作れない（パッケージ外から `Value{}` を作れても、型名がなくセルとして使えない）。コードの中に `Value{}` を作る経路はなく、`Rows` は全セルを `NewValue` で埋める。失敗のシナリオを示せない（推測）。
- 初出: B-033
- 再出: 0

## R-048 `[][]Value` から `[][]string` への変換を `dump` とテストのヘルパーで繰り返している
- 対象: internal/dump/dump.go、internal/source/itest_test.go の rowsOf
- 指摘: 同じ変換のループが 2 か所にあり、共通の `LiteralRows` にまとめるべき。
- 却下の理由: 行単位の変換は `sqlvalue.Literals` にまとめ済み。残るのは `range` 1 つの数行で、2 か所のみ。B-034 でライタがインターフェースになると、`dump` 側の変換は消える。好みの問題。
- 初出: B-033
- 再出: 0

## R-049 `dump` のリテラル化の段にユニットテストがない
- 対象: internal/dump/dump.go の dumpDB
- 指摘: CLAUDE.md の「テストを先に書く」に反して、`dump` 側の変換のテストが単体テストにない。
- 却下の理由: 変換は `sqlvalue.Literals`（`TestLiterals`）と `Value.Literal`（`TestValueLiteral`）で単体テスト済み。`Rows` の並べ替えと出力のバイト列は、既存の統合テスト（`TestRowsNoKeyDuplicates`、`TestValueLiterals`、dump の統合テスト）が見ており、MySQL 8.0 / 8.4 で実行済み。受け入れ条件は「既存のテストが変更なしで通る」。
- 初出: B-033
- 再出: 0

## R-050 `Writer` のインターフェースが `schemafile.View` と MySQL の `SHOW CREATE` 文字列を持つ
- 対象: internal/writer/writer.go の Schema
- 指摘: 他 DBMS のライタが MySQL 向けの型・DDL 文字列に依存する。ビューやテーブル定義を構造で持つべき。
- 却下の理由: B-034 の範囲は「インターフェースを定義し、MySQL 向けをその実装にする」こと（受け入れ条件）。定義を構造化するには `source` が読み出す形を変える必要があり、PostgreSQL / SQLite の方言差を扱う B-035、B-036 の範囲。`Schema` の doc コメントで MySQL の `SHOW CREATE` 文字列であることを明記済み。失敗のシナリオ（現時点で壊れるもの）は示せない。
- 初出: B-034
- 再出: 0

## R-051 `DataParts` にエラー戻り値がない
- 対象: internal/writer/writer.go の Writer.DataParts
- 指摘: 描画できない値を持つ将来のライタが、エラーを返せず `Part` の中で失敗するしかない。
- 却下の理由: MySQL 向けの実装は失敗しない（`sqlvalue.Literals` はエラーを返さない）。失敗を返す具体的なライタは存在せず、推測。`Part` の戻り値でエラーは報告でき、`dump` はそれを書き出し失敗として扱う（一時ファイルは残らない）。必要になる B-035 で、実際の失敗の形に合わせてシグネチャを決める。
- 初出: B-034
- 再出: 0

## R-052 `dump` の `Writer` 経由の配線が単体テストにない
- 対象: internal/dump/dump_test.go の TestWritesThroughWriter
- 指摘: ライタ経由で書く配線のテストが `MYSQLDANCE_TEST_DSN` を要する統合テストで、`task test` では走らない。
- 却下の理由: `Run` は先に MySQL に接続するので、配線を通すには実機が要る。CLAUDE.md の運用どおり、`internal/dump` を変えたときは `task test:integration` を通す。この項目では MySQL 8.0 / 8.4 で実行済み。切り出せる部分（`dataParts` の 0 件の拒否、`Data` と `Writer` の併用の拒否）は単体テストにした。
- 初出: B-034
- 再出: 0

## R-053 SQLite ライタで、大文字小文字だけ違うテーブル名が衝突する
- 対象: internal/writer/sqlite.go の WriteSchema（`taken`）
- 指摘: `Users` と `users` が同じ DB にあると、`taken` を小文字で引くので後のテーブルが前のテーブルを上書きし、リストアで `table already exists` になる。
- 却下の理由: 到達しない。`dump` が出力ファイル名を小文字にして衝突を検査し（`claim`）、衝突する名前は書き出す前にエラーにする（設計書 4.1 節、`TestOddNamesAndCaseCollision`）。ライタに届くテーブル名は、小文字にして一意である。
- 初出: B-036
- 再出: 0

## R-054 SQLite ライタが AUTO_INCREMENT を警告しない
- 対象: internal/writer/sqlite.go の sqliteColumn（`ColumnDef.AutoIncrement`）
- 指摘: 単一列の `INTEGER PRIMARY KEY` でない `AUTO_INCREMENT` 列は、SQLite で自動採番されなくなるのに、警告がない。
- 却下の理由: 仕様どおり。MySQL 向けも `AUTO_INCREMENT=N` を出力から除いており（README の「AUTO_INCREMENT is not restored」）、SQLite 向けは README の「SQLite output」に「`AUTO_INCREMENT` は引き継がない」と書いた。出力されるデータの値は変わらない。単一列の整数主キーは SQLite の rowid の別名になり、採番は続く。
- 初出: B-036
- 再出: 0

## R-055 SQLite ライタの警告が、後続の失敗で捨てられるファイルについても出る
- 対象: internal/dump/dump.go の dumpDB（`Warn`）、internal/writer/sqlite.go の WriteSchema
- 指摘: スキーマの書き出し後に別の失敗でダンプ全体が巻き戻っても、そのスキーマファイルについての警告が残る。
- 却下の理由: 警告は入力（MySQL の定義）について出すもので、MySQL 向けの警告（非 InnoDB、大きなテーブル）も、書き出しの前に出して同じく巻き戻りで残る。失敗した実行の警告が残っても害はなく、実行が失敗したことはエラーで分かる。`WriteSchema` が失敗したときに出さないのは、出力できなかった定義を「出力しない」と言わないための最低限。
- 初出: B-036
- 再出: 0

## R-056 `Snapshot.Defs` が `listTables` をもう一度実行する
- 対象: internal/source/def.go の Defs
- 指摘: `Tables` と `Views` が読んだテーブル一覧を再利用せず、`--target sqlite` のとき DB ごとに `information_schema.TABLES` を余分に 1 回引く。
- 却下の理由: 効率だけの指摘で、失敗のシナリオはない。`--target sqlite` のときだけ、DB ごとに 1 クエリ。`Tables`、`Views` も同じ方式で独立に引いており（取得部をテーブル単位で独立に呼べる構造、設計書 8 節）、一覧のキャッシュを `Snapshot` に持たせると、`Use` で捨てる状態が増える（R-007、B-021 の「隠れた状態をなくす」と逆向き）。
- 初出: B-036
- 再出: 0

## R-057 BIT の規則が `sqliteType`、`sqliteDefault`、`SQLiteLiteral` に分かれている
- 対象: internal/writer/sqlite.go の sqliteType・sqliteDefault、internal/sqlvalue/sqlite.go の SQLiteLiteral
- 指摘: BIT(n) の幅の閾値（63）が列の型を決める側にだけあり、値のリテラル化は幅を知らないので、食い違うと型と値がずれる。
- 却下の理由: 食い違いは起きない。`SQLiteLiteral` は、値が int64 に収まれば素の整数、収まらなければ文字列で書く。列が `INTEGER`（幅 63 以下）なら値は必ず収まり、`TEXT`（幅 64）なら素の整数も文字列も値を変えずに入る。`TestSQLiteValuesRoundTrip` が BIT(64) の 0x7f..、0xff..、BIT(8) で確認している。型の規則を 1 つにまとめる変更は、挙動を変えずに構造だけ変える好みの問題。
- 初出: B-036
- 再出: 0

## R-058 AUTO_INCREMENT・ENUM/SET の制約・照合順序が PostgreSQL 向けの出力で警告なしに落ちる
- 対象: internal/writer/postgres.go の Postgres（pgColumnType）
- 指摘: `AUTO_INCREMENT` が素の整数になり、`ENUM`/`SET` が制約なしの `text` になり、照合順序が落ちるのに `Warn` が出ない。「黙って落とさない」に反する。
- 却下の理由: 設計書 10.5 節の【判断】（`AUTO_INCREMENT` はカウンタを復元しない）と確定した仕様どおりで、README の「PostgreSQL output」に明記している（`AUTO_INCREMENT` は素の整数、コメント・文字コード・照合順序は落とす、`ENUM`/`SET` は `text`）。値は一つも変わらず、全行が復元される。SQLite 向け（B-036）も同じ扱いで、警告は定義を表せないとき（生成列、CHECK など）に限る。毎回出る警告は雑音になる。
- 初出: B-035
- 再出: 0

## R-059 `CURRENT_TIMESTAMP(n)` の既定値が精度を落として `CURRENT_TIMESTAMP` になる
- 対象: internal/writer/postgres.go の postgresDefault
- 指摘: `DEFAULT CURRENT_TIMESTAMP(6)` が精度なしの `CURRENT_TIMESTAMP` として書かれ、警告もない。
- 却下の理由: PostgreSQL は既定値を列の精度（`timestamp(n)` / `timestamptz(n)`）に丸めて入れるので、`CURRENT_TIMESTAMP` と `CURRENT_TIMESTAMP(n)` は同じ値になる。列の精度は `pgPrecision` で MySQL の列から引き継いでいる。値の違いを示すシナリオはない。
- 初出: B-035
- 再出: 0

## R-060 接頭辞インデックスを列全体のインデックスにすると、大きな値の復元が失敗する
- 対象: internal/writer/postgres.go の writePostgresTable（`Prefix`）
- 指摘: `KEY(body(100))` を列全体のインデックスにすると、約 2.7KB を超える値で PostgreSQL の btree の行サイズ上限に当たり、復元が失敗する。警告はダンプ時にしか出ない。
- 却下の理由: 失敗は復元時にエラーとして必ず出て、握りつぶされない（不変条件は満たす）。ダンプ時にも警告を出している。PostgreSQL に接頭辞インデックスはなく、代わりに式インデックスを作ると意味が変わる。SQLite 向け（B-036）も同じ方針。
- 初出: B-035
- 再出: 0
- 見直し: B-142（設計書 11 節）。実機で、2,693 文字（圧縮が効かない値）から復元が止まることを確かめた。「式インデックスは意味が変わる」は、UNIQUE では当たらない（MySQL に近い）。この却下は、設計書の案を実装する項目が入るまで残す。B-251 で実装し、主キー以外は解消した（`hash` か式のインデックス、収まらなければ警告して落とす。B-287 から、列全体が必ず収まる非 UNIQUE は列全体の btree）。B-291 で接頭辞のないインデックスと主キーも扱った（非 UNIQUE は `hash` や先頭側の btree に変え、接頭辞のない UNIQUE と主キーは警告する）。残るのは、警告どおり大きな値で復元が止まる UNIQUE と主キーだけになった。

## R-061 `TableInfo.Def` が `dump` の設定する裏口のポインタである
- 対象: internal/source/source.go の TableInfo.Def、internal/dump/dump.go の dumpDB
- 指摘: `Writer` のインターフェースに定義を渡す場所がなく、`TableInfo.Def` を `dump` が埋める形は裏口になっている。
- 却下の理由: `DataParts` に定義を渡す方法として、引数を足す案と比べて選んだ設計。ライタが `WriteSchema` で見たものを覚える形（呼び出し順への依存、B-021 で外したもの）にせず、毎回の呼び出しの入力として明示している。引数を足すと `Writer` の全実装とテスト 8 か所の署名が変わるが、得るものは同じ。`NeedsDefs` が false のライタには `nil` で、挙動は変わらない。ヘルパー（`emit`、`outputColumns`）の置き場所の指摘は受け入れて `writer.go` に移した。
- 初出: B-035
- 再出: 0

## R-062 `viewRefs` の部分文字列照合が偽の依存を作り、循環でエラーになりうる
- 対象: internal/source/dialect.go の viewRefs
- 指摘: 文字列リテラルの中の `` `db`.`b` `` などが偽の依存になり、2 つのビューが循環して並べ替えが失敗する。
- 却下の理由: 循環はダンプのエラーにならない。`schemafile.OrderViews` は循環を見つけると、残りを名前順で末尾に足す（schemafile.go の OrderViews のコメントとコード）。ダンプは失敗しない。ただし偽の辺が本物の依存と循環を作ると、残りが名前順になって本物の依存の順が崩れ、復元で `CREATE VIEW` が参照先の無さで失敗しうる（B-146 で認めた影響。ダンプの時点では分からず、復元で初めて出る）。リテラルに別のビューの修飾名を書くビューは現実には稀で、VIEW_TABLE_USAGE がない MariaDB では他に構文解析なしの手段がない。コメントに理由を書いた。大文字小文字の指摘（同じ関数）は受け入れて直した。
- 初出: B-038
- 再出: 1（B-146: 偽の循環で本物の依存の順が崩れ、復元で失敗しうる影響を書き足した）

## R-063 MariaDB の `INVISIBLE` 列が EXTRA に出ず、黙って落ちる
- 対象: internal/source/dialect.go の mariadb（`columns` を共有）
- 指摘: MariaDB が EXTRA に `INVISIBLE` を出すか未確認で、出さないと `ListColumns` が偽になり列が落ちる。
- 却下の理由: 設計書 11 節（B-037）で `INVISIBLE` は MySQL と同じと実機で確認済み。さらに `TestMariaDBRoundTrip`（`hid INT INVISIBLE`）が MariaDB 11.4 で、全列（`INVISIBLE` を含む）の値の一致まで通る。
- 初出: B-038
- 再出: 0

## R-064 SEQUENCE / SYSTEM VERSIONED を含む MariaDB の DB が丸ごとダンプできない
- 対象: internal/source/source.go の checkTableType
- 指摘: 通常の MariaDB のオブジェクトなのに、1 つあるだけで DB 全体が失敗する。落とすか出力すべき。
- 却下の理由: B-038 の確定した仕様（「エラーにする。出力はしない」）。SYSTEM VERSIONED は `SELECT` が履歴行を返さず、黙って落とすと「黙って落とさない」に反する。README の MariaDB 節に明記し、`TestUnsupportedTableTypes` / `TestUnsupportedTableTypeKeepsPreviousDump` で、名前つきのエラーと、既存ファイルが変わらないことを確認済み。対応するのは別項目。
- 初出: B-038
- 再出: 0

## R-065 `'a' || 'b'` のような式の既定値が、引用符で始まり終わるため文字列として扱われる
- 対象: internal/source/dialect.go の mariadbColumnDefault
- 指摘: 先頭と末尾が `'` の値を文字列リテラルとして切り取るので、式を取り違える。
- 却下の理由: MariaDB 11.4 の実機で、式の既定値は `('a' or 'b')`（括弧つき）や `concat('a','b')`（関数）で報告され、引用符で始まり終わる式は出なかった。リテラルでない既定値は構文上、括弧か関数になる。
- 初出: B-038
- 再出: 0

## R-066 `viewDefinitions` が 1 つのビューの定義が空だと全体を失敗させる
- 対象: internal/source/dialect.go の viewDefinitions
- 指摘: SHOW VIEW 権限のないビューなどで、MySQL の経路は失敗しないのに MariaDB だけ失敗する。
- 却下の理由: 空の定義を「依存なし」と読むとビューの順序が黙って狂う（不変条件に反する）ため、エラーが正しい。`Views` は先にビューごとに `SHOW CREATE VIEW` を実行するので、権限がなければ MySQL でもそこで失敗する。挙動は同じ。
- 初出: B-038
- 再出: 0

## R-067 `SELECT VERSION()` をセッション設定より先に実行する順序のリスク
- 対象: internal/source/source.go の start
- 指摘: セッションを固定する前にクエリを実行する。順序の依存にテストがない。
- 却下の理由: 失敗のシナリオがない（`VERSION()` の結果は sql_mode や文字コードに依存しない）。方言がセッション設定を決めるので、この順序が必要。`TestSessionSettingsPinned` が、敵対的な sql_mode から始めた接続で、設定の固定を両サーバーで確認する。
- 初出: B-038
- 再出: 0

## R-068 MariaDB の `Type` の表示幅（`int(11)`）を使う書き出し側が未確認
- 対象: internal/source/def.go の ColumnDef.Type、internal/writer の sqlite.go / postgres.go
- 指摘: tinyint(1) と同じ種類の問題が、他の型に残る。
- 却下の理由: 失敗のシナリオを示せない。`Type` の幅を読むのは、`tinyint(1)`（修正済み）、`bit(n)`、`decimal(p,s)`、`char/varchar(n)`、時刻型の精度だけで、整数型は `DataType` で決まる（postgres.go の pgColumnType、sqlite.go の sqliteType）。`pgPrecision` は時刻型にしか使わない。`TestSQLiteRoundTrip` は MariaDB で通る。PostgreSQL は `task test:integration:mariadb` で確認する。
- 初出: B-038
- 再出: 0

## R-069 （撤回済み。B-141 で受け入れた）MySQL 5.7 で `show_create_table_verbosity` を設定しないと、グローバル設定で出力が変わる
- 対象: internal/source/dialect.go の mysql57（session, tolerate）
- 指摘: 5.7.22 以降でグローバルが `ON` のサーバーは `ROW_FORMAT=DYNAMIC` が出力に入り、同じスキーマでも出力が変わる。決定性に反する。
- 却下の理由（B-141 で見直し、指摘を受け入れた。この項目は撤回済み）: 当時は、確定した仕様そのもの（B-040 の「セッション設定から `show_create_table_verbosity` を外す」）として却下した。しかし 5.7.21 以前の失敗は、`SET` を送ってエラー 1193（`Unknown system variable`）だけを無視すれば避けられ、版を見分ける必要はない。グローバルが `ON` の 5.7.22 以降で出力が変わるのは、決定性の不変条件に反する。今は 5.7 も `SET` を送り、`dialect.tolerate` でエラー 1193 だけを無視する。他のエラーは失敗のまま。
- 初出: B-040
- 再出: 0

## R-070 復元用サーバーのホストポート（33063）が固定
- 対象: Taskfile.yml の test:integration:one（RESTORE_PORT）
- 指摘: 同時に 2 つの統合テストを動かすと `docker run` が失敗する。
- 却下の理由: 既存の `PORT`（33061）と `PG_PORT`（33062）も固定の既定値で、`task test:integration PORT=...` と同じく変数で変えられる。同時実行を前提にした作りではない。
- 初出: B-040
- 再出: 0

## R-071 mysql57 が mariadb と同じ差し替えの型で、`columnDefault` の `dataType` 引数が 1 つの方言でしか使われない
- 対象: internal/source/dialect.go の mysql57 / columnDefault
- 指摘: 差し替えの重複と、未使用の引数。
- 却下の理由: 好みの問題で、`CLAUDE.md` の規約にない。セッション設定は `sessionNoVerbosity` で共有済み。B-039 の設計（設計書 11 節）が `columnDefault` に `DATA_TYPE` を渡す方式を決めている（`varchar` の `DEFAULT 'CURRENT_TIMESTAMP'` と区別するため）。
- 初出: B-040
- 再出: 0

## R-072 `isMySQL57` がテストのパッケージごとに実装されている
- 対象: internal/source/itest_test.go、internal/dump/mysql57_test.go
- 指摘: 判定が 3 か所（`isMariaDB` を含む）に重複し、本番の `dialectFor` とずれうる。
- 却下の理由: `isMariaDB` と同じ流儀の、パッケージごとのテスト用判定。テストが本番の判定を呼ぶと、本番が間違ったときにテストも一緒に間違う（「本番のコードは聞かない」という `isMariaDB` の方針）。
- 初出: B-040
- 再出: 1（B-095。5.6 用に `isMySQL56` / `serverVersion` を足したときに再び出た。両パッケージの `serverVersion` に理由のコメントを足した）

## R-073 特権テストのユーザー名がデータベース名の接尾辞から作られ、長さの上限を超えうる
- 対象: internal/source/parallel_snapshot_test.go の TestParallelSnapshotPrivileges
- 指摘: `mds_` / `mdr_` に DB 名の接尾辞を付けたユーザー名が、32 文字（5.7 と MariaDB は 16 文字）を超えて `CREATE USER` が失敗しうる。
- 却下の理由: 接尾辞は `testDB` が作る 12 桁の 16 進数（`mysqldance_test_` + 6 バイト）で固定長。ユーザー名は 16 文字で、どの版の上限にも収まる。既存の `TestLockNeedsReloadPrivilege`（`mdance_` + 接尾辞）と同じ作り方で、8.0 と 8.4 で通った。
- 初出: B-041
- 再出: 0

## R-074 B-041 で確かめていない版・環境（RELOAD を付けられない環境など）への対応が B-042 の受け入れ条件にない
- 対象: BACKLOG.md の B-042、設計書 6.1
- 指摘: `RELOAD` が無い環境でのフォールバックや明示的なエラーが B-042 の条件にない。「黙って落とさない」に反する。
- 却下の理由: 失敗のシナリオがない。`RELOAD` が無いときは、今の `source.Open` が RELOAD と `--no-lock` を挙げたエラーで失敗する（`TestLockNeedsReloadPrivilege`）。並列取得も同じ `FLUSH TABLES WITH READ LOCK` を使うので、同じ経路を通る。確かめていない項目は設計書 6.1 に列挙した。B-041 の範囲は方式の検証で、B-042 の条件を変えるのは範囲外。
- 初出: B-041
- 再出: 0

## R-075 `--jobs` がテーブル数より大きいと、使わない接続を開き、無駄にロックを取る
- 対象: internal/source/source.go の startParallel
- 指摘: 2 テーブルの DB に `-j 64` を指定すると 65 接続を開き、RELOAD とロックが要る。
- 却下の理由: 利用者が明示した値で、動作は仕様どおり（失敗も不整合も起きない）。`Open` はテーブル数を `Tables` より前に知らないので、丸めるには接続の遅延オープンが要り、B-042 の範囲を超える。README の「Parallel reads」に接続数（N + 1）を書いている。
- 初出: B-042
- 再出: 0

## R-076 `--jobs` を上げるとメモリ使用量が N 倍になる
- 対象: internal/dump/dump.go の dumpDB / writeTable
- 指摘: N テーブルの全行が同時にメモリに載り、`-j 1` で動いた巨大テーブルで OOM になりうる。
- 却下の理由: 確定した仕様に「N 本のテーブルの全行が同時にメモリに載る」と明記済みで、README の「Parallel reads」と Limitations に書いた。解消は行のストリーム化（B-044、B-045）の範囲。既定は 1。
- 初出: B-042
- 再出: 0

## R-077 複数ファイルに分割した名前の衝突検査が、全テーブルの書き出し後になる
- 対象: internal/dump/dump.go の dumpDB（分割後の `claim`）
- 指摘: 衝突の検出が遅くなり、無駄な読み出しが増える。
- 却下の理由: 検出が遅れるだけで、エラーは commit の前に必ず返り、出力先は変わらない（R-029 と同じ）。claim をテーブル順に行うのは、並列でも返るエラーを決定的にするため（確定した仕様）。
- 初出: B-042
- 再出: 1（B-044: ストリーム化で無駄になる書き込みが増える指摘。`dumpDB` の `claim` にコメントを足した）

## R-078 `firstError` が `context.Canceled` を包んだ本物のエラーを、キャンセルの副作用として読み飛ばす
- 対象: internal/dump/dump.go の firstError
- 指摘: ドライバが `context.Canceled` を包む本物のエラーを返すと、テーブル順の保証が崩れる。
- 却下の理由: 推測。親の ctx が生きているのに `Canceled` で失敗するのは、eachTable が自分でキャンセルした場合だけで、その前に本物のエラーが必ず 1 つある。全てが Canceled 型のときは先頭を返す。
- 初出: B-042
- 再出: 0

## R-079 `Close` が全読み出し接続に順に ROLLBACK し、タイムアウトを共有する
- 対象: internal/source/source.go の Close
- 指摘: キャンセル後に死んだ接続の ROLLBACK のエラーが並び、停止したサーバーでは先頭の ROLLBACK が時間を使い切る。
- 却下の理由: 1 接続のときと同じ設計（R-022、R-025）。ROLLBACK に失敗しても、その後で全接続を閉じるのでセッションとトランザクションは終わる。失敗は報告されるべきエラーで、握りつぶさない。統合テスト（TestJobsCloseEndsEverySession）で全セッションが閉じることを確認した。
- 初出: B-042
- 再出: 0

## R-080 `Jobs` と `NoLock` の検査が `Open` と `main` で重複している
- 対象: internal/source/source.go の Open、cmd/mysqldance/main.go
- 指摘: 同じ検査が 2 か所にあり、ずれうる。
- 却下の理由: 好みの問題。`main` は使い方のエラー（フラグ名つき）、`Open` はライブラリとして直接呼ばれたときの防御で、メッセージの宛先が違う。両方をテスト済み（TestRunUsageErrors、TestJobsRejectedBeforeConnecting）。
- 初出: B-042
- 再出: 0

## R-081 `TestJobsTablesAndWarningsSameAsSerial` は `Tables` が `Jobs` を読まないので失敗しえない
- 対象: internal/source/jobs_test.go の TestJobsTablesAndWarningsSameAsSerial
- 指摘: `Snapshot.Tables` は先頭の接続だけを使い `Jobs` を参照しないので、並列度を変えても比べるのは同じ呼び出しで、何も確かめていない。
- 却下の理由: 確定した仕様（B-043）は「テーブル一覧と警告は並列度によらず先頭の接続で直列に出る」ことの固定で、今の実装がそうであることが前提。メタデータの読み出しを並列側に移す変更が入ったときに、順序の退行を捕まえる回帰テストとして置いている。失敗するシナリオを今の実装で作れないのは、テストが守る性質が成り立っているため。
- 初出: B-043
- 再出: 0

## R-082 並列の読み出し中に出る警告の順序が検証されていない
- 対象: internal/dump/jobs_determinism_test.go の TestJobsOutputAndLogIndependentOfJobs
- 指摘: MySQL ライタのログは空どうしの比較で、並列の読み出し中の警告の順序は確かめていない。
- 却下の理由: 並列の読み出し・描画（`writeTable`）は警告を出さない。警告の出どころは `source.Tables`（先頭の接続）と `Schema.Warn`（`WriteSchema` の中）で、どちらも直列。存在しない経路のテストは書けない。`writeTable` が警告を出すようになる項目で、その順序のテストも一緒に足す。
- 初出: B-043
- 再出: 0

## R-083 閉じないスナップショットの接続数
- 対象: internal/source/jobs_test.go の TestJobsTablesAndWarningsSameAsSerial
- 指摘: 1 テストで最大 1 + 2 + 8 接続を開き、`max_connections` を使い切りうる。
- 却下の理由: `openSnapshot` が `t.Cleanup` で閉じ、使う接続は最大 11 本で、既定の `max_connections`（151）に対して十分小さい。（グローバルの `largeTableRows` の書き換えが `t.Parallel` と競合するという指摘は、B-051 でグローバルを `Config.LargeTableRows` にしたので無くなった。）
- 初出: B-043
- 再出: 0

## R-084 キーのあるテーブルの書き出しが途中で失敗すると、`rows.Close()` が残りの行を読み捨てる
- 対象: internal/source/source.go の EachRow
- 指摘: 書き込みの失敗で戻っても、ドライバが結果の残りを読み切るので、中止が全表の読み出し時間だけ遅れる。
- 却下の理由: 遅れは 1 テーブルの全走査までで、出力・決定性・データには影響しない（失敗時は commit されず、一時ファイルは消える）。コンテキストを取り消して接続を壊す案は、同じ接続の読み出しスナップショットも壊すため、`EachRow` の後に同じ `Snapshot` を使える性質（`TestEachRowStopsOnCallbackError`）を失う。100 万行の読み出しは数秒で、測定した問題も示せない。
- 見直し（B-145、設計書 23 節）: 3,000 万行（MySQL 8.4.13）で測った。失敗から `dump.Run` が戻るまでは、10% で失敗すると約 9.5 s（残り 2,700 万行の読み捨て）、90% で約 0.8〜1.1 s で、残りの行数にほぼ比例する。非 InnoDB の表があるとき（`--jobs` の値によらない）は、その間もグローバル読み取りロックが保たれ、別接続の `INSERT` が同じ時間待たされた。InnoDB だけなら `--jobs 2` 以上でもロックは先に解放済みで、待たされない。**却下は変えない**（失敗した実行の最大約 10 s で、出力・決定性には影響しない）。ただし「同じ `Snapshot` を使える性質を失う」は理由として弱い: 失敗した `EachRow` の後に同じ `Snapshot` を使う本番の経路は無く（`Close` の `ROLLBACK` だけ）、その性質を使うのは `TestEachRowStopsOnCallbackError` だけ。テーブルが桁違いに大きい環境で遅れが問題になったら、接続を捨てる案を再検討する。
- 初出: B-044
- 再出: 0

## R-085 行ごとにハッシュを 2 回計算し、文字列を 2 回作る
- 対象: internal/datafile/stream.go の Stream.Add / fileStream.add
- 指摘: ファイルの区切り（`keyHash`）と INSERT の区切りで、同じ行を別々にハッシュする。
- 却下の理由: 旧実装（`Split` と `WriteStatements`）と同じ計算量で、増えていない。割り当ての削減は B-017 の範囲で、出力は変わらない。
- 初出: B-044
- 再出: 0

## R-086 `Snapshot.Rows` と `datafile.Write` / `WriteStatements` / `Split` が、本番のコードから呼ばれずテスト専用になった
- 対象: internal/source/source.go の Rows、internal/datafile/datafile.go
- 指摘: 全行をメモリに載せる公開メソッドや、本番で使わない関数が残っている。`_test.go` に移すべき。
- 却下の理由: 好みの問題で、失敗のシナリオがない。`Rows` は `EachRow` を集めるだけの薄い関数で、統合テストの比較に使う。`Write` / `WriteStatements` は `Stream` の 1 ファイル用の入口で、`Split` は旧実装との差分テストで境界の規則を独立に確かめる基準（コピーを持つと規則がずれたときに検出できない）。
- 初出: B-044
- 再出: 0

## R-087 トリガーの `character_set_client` / `collation_connection` を残さない
- 対象: internal/schemafile/triggers.go の WriteTriggers
- 指摘: 作成時の接続の文字コードを残さないと、復元したトリガーの属性が変わり、照合順序に敏感な比較の挙動が変わりうる。
- 却下の理由: B-046 で確定した仕様（設計書 12 節の B-046、README の Triggers 節）。全ファイルは固定ヘッダーの `SET NAMES utf8mb4` で流し、本体のテキストは `utf8mb4` で読み書きするので、本体の文字は変わらない。属性まで残すと、出力に作成時の接続ごとの値が混ざり、全ファイルを 1 つの文字セットで流す方針に合わない。`sql_mode` は本体の解釈を変えるので残す。
- 影響（B-146 で書き足した）: 文字セットと照合順序はオブジェクトごとに `information_schema` に保存された値で、残しても決定性は損なわない。残さない理由は、全ファイルを `SET NAMES utf8mb4` で流す方針（出力を 1 つの文字セットにそろえる）にある。その代償として、`utf8mb4` 以外の接続で作ったトリガー・ルーチン・イベントの本文にある文字列リテラルは、復元後は `utf8mb4` の照合順序で比較される。照合順序に敏感な比較の結果が変わりうる。ルーチンの文字列引数と `Database Collation` も同様。意図した仕様の損失で、README の Routines / Triggers / Events の節に「残さない」と書いてある。
- 初出: B-046
- 再出: 2（B-048: イベントの `character_set_client` / `collation_connection` / `Database Collation` でも同じ指摘。理由は同じで、`schemafile.WriteEvents` にコメントを足した。B-146: 理由の「決定性に反する」は成り立たないので、書き換えた）

## R-088 ダンプしたテーブルに属さないトリガーも出力される
- 対象: internal/dump/dump.go の dumpDB（snap.Triggers）
- 指摘: `snap.Tables` が飛ばしたテーブルのトリガーが出て、復元で `CREATE TRIGGER` がテーブル欠落で失敗する。
- 却下の理由: `source.Tables` は BASE TABLE を 1 つも飛ばさない（警告は出すが全て返す。source.go の Tables）。トリガーは BASE TABLE にしか付かないので、全トリガーの表はダンプされるテーブルに含まれる。
- 初出: B-046
- 再出: 0

## R-089 SHOW CREATE TRIGGER を `snap.Readers()` で並列化する
- 対象: internal/source/triggers.go の Triggers
- 指摘: トリガーが数千あると 1 件ずつの往復で遅い。
- 却下の理由: 失敗のシナリオがない速度の好み。ビューの `SHOW CREATE VIEW` も同じ直列で、トリガーが数千ある DB は想定の規模（MVP は小さな DB）の外。並列化は別の項目で測ってから決める。
- 初出: B-046
- 再出: 0

## R-090 トリガーに `StripDefiner`（ビュー向けの正規表現）を使っている
- 対象: internal/writer/mysql.go の WriteTriggers
- 指摘: 特殊な DEFINER の書き方だと正規表現に一致せず、DEFINER が残る。
- 却下の理由: `SHOW CREATE TRIGGER` の DEFINER は `SHOW CREATE VIEW` と同じく常にバッククォートで引用された `` `u`@`h` `` で出る。正規表現の `ident` はこの形を扱い、`TestStripDefinerQuotedUsers` が特殊な文字を含むユーザー名を確かめている。トリガーの出力でも `DEFINER` が残らないことは統合テストで確認した。
- 初出: B-046
- 再出: 1（B-048: イベントの `StripDefiner` でも同じ指摘。`SHOW CREATE EVENT` も同じ引用形で、`TestStripDefinerEvent` と統合テスト `TestEventsRoundTrip` が `DEFINER` が残らないことを確かめている）

## R-091 テストの `clientStatements` が mysql クライアントの近似でしかない
- 対象: internal/dump/dump_test.go の clientStatements
- 指摘: 文字列やコメントの中の区切り文字など、本物のクライアントと違う扱いがあり、テストが通っても実際の復元が失敗しうる。
- 却下の理由: ヘルパーはダンプが出す形（`DELIMITER` の行と、文の末尾の区切り）だけを扱う。文字列やコメントの中の区切り文字は、`chooseDelimiter` が文の中に現れない区切りを選ぶので起きない（`TestWriteTriggersDelimiterAvoidsBody`）。本物の `mysql` クライアントでの復元は、統合テスト `TestMySQLRestoreWithClient`（B-140）が、コンテナの中の `mysql` に各ファイルを流して確かめる。`clientStatements` は他のテストの近似のまま残る。
- 初出: B-046
- 再出: 0

## R-092 `Open` を出力先の準備より前に呼ぶと、ローカルの失敗までロックを持つ
- 対象: internal/dump/dump.go の Run（Open の後の prepareOutDir / sweepTemps）
- 指摘: 非 InnoDB のテーブルや `--jobs` 2 以上では `Open` がグローバルな読み取りロックを取る。その後 `prepareOutDir` や `sweepTemps` が失敗すると、その間ロックを持ったままになる。
- 却下の理由: 受け入れ条件（B-056）が「不備のある DB の指定では出力先を作成・削除しない」ことなので、`Open` を先にするのは仕様の帰結。`prepareOutDir` と `sweepTemps` はローカルの短い処理で、失敗しても `defer` の `snap.Close` がロックを解く。データの破損や欠落はない。好みの問題。
- 初出: B-056
- 再出: 0

## R-093 全 DB の存在確認と `Use` で、同じ問い合わせを 2 回行う
- 対象: internal/source/source.go の checkDatabases / use
- 指摘: 各 DB を `checkDatabases` と `Use` で 2 回確かめる。確認の場所が複数ある。
- 却下の理由: 前者はロックの前に不備を見つけるため、後者は `USE` の直前にそのスナップショットで確かめるため（確認から読み出しの間に DB が消えるのを検知する）。DB 数ぶんの軽い 1 行の問い合わせで、実測しても無視できる。システム DB の確認は `checkDatabase` に集約済み。
- 初出: B-056
- 再出: 0

## R-094 確認とロックの間に DB が削除されると、出力先を触った後で失敗する
- 対象: internal/source/source.go の start / startParallel（checkDatabases の後）
- 指摘: 確認の後、ロックの前後で DB が削除されると、後の `Use` で初めて分かり、そのときには出力先が作られている。
- 却下の理由: その場合も失敗は最終パスの変更より前で、`Run` は一時ファイルを消して終わる（README の「Failure handling」）。ダンプ中の DDL に対する競合は、README が「DDL を同時に走らせない」前提にしている範囲。再現テストは書けない（時間窓）。
- 初出: B-056
- 再出: 0

## R-095 `TestSameDatabasesTwiceSameChecksum` が変更と関係ない
- 対象: internal/dump/dump_test.go の TestSameDatabasesTwiceSameChecksum
- 指摘: 既存の決定性のテストと重複し、実行時間が増える。
- 却下の理由: 受け入れ条件（B-056）の 3 つ目が「同じ指定で 2 回作ったデータが一致する（行のチェックサムで確認する）」を求めている。複数 DB の指定（今回の変更が触る経路）で全ファイルのチェックサムを比べるテストは、他に無い。
- 初出: B-056
- 再出: 0

## R-096 `lockGlobal` の後始末の `SET SESSION lock_wait_timeout = DEFAULT` が元の値に戻さず、失敗も見ない
- 対象: internal/source/source.go の lockGlobal
- 指摘: セッションに元から別の値があると、サーバーの全体値に置き換わる。リセットの失敗を無視し、取り消された ctx を使う。
- 却下の理由: この接続のセッション値は、ツール自身が組み立てた接続（DSN に `lock_wait_timeout` を入れない）で、`lockGlobal` でしか設定しない。元の値は常にサーバーの値なので `DEFAULT` が元の値と同じ。リセットに失敗する場面（接続が壊れた、ctx が取り消された）では、以降の読み出しも失敗するので、黙って壊れたデータにはならない。コードにその理由のコメントを足した。
- 初出: B-057
- 再出: 0

## R-097 既定の `--lock-timeout 30s` は、長い文を待っていた従来の実行を失敗させる
- 対象: cmd/mysqldance/main.go の `--lock-timeout` の既定値
- 指摘: 既定を 30 秒にすると、従来は待って成功した実行が、既定で失敗する（互換性）。0 を既定にすべき。
- 却下の理由: 既定値と、超えたらエラーで終了することは、B-057 の仕様確定でユーザーが選んだ（`30s`、`0` は上限なし）。無限に近い待ちで他の文を巻き込み続けるのが、この項目で直す問題。README のフラグ表と「Non-InnoDB tables and the read lock」に、上限と回避方法（延ばす、`0`、`--no-lock`）を書いた。
- 初出: B-057
- 再出: 0

## R-098 FTWRL を取らない実行で `--lock-timeout` が黙って無視される
- 対象: cmd/mysqldance/main.go の `--lock-timeout`
- 指摘: `--no-lock` や InnoDB だけの `--jobs 1` ではロックを取らず、フラグが何もせず警告も出ない。
- 却下の理由: 上限は「ロックを取るなら、待ちはこれまで」という条件で、取らないなら守るべき待ちが無い。読めない列や衝突するファイル名のように、データを落とすわけではない（CLAUDE.md の「黙って落とさない」の対象外）。既定で常に 30s が入るので、警告を出すと InnoDB だけの普通の実行に毎回警告が出てしまう。
- 初出: B-057
- 再出: 0

## R-099 `TestLockTimeout` が実時間に依存し、遅く、不安定になりうる
- 対象: internal/source/lock_test.go の TestLockTimeout
- 指摘: 6 秒の `SLEEP` と 4 秒の上限で CI が不安定になる。ゴルーチンの `t.Errorf` がテスト終了後に走りうる。
- 却下の理由: 受け入れ条件が「長いクエリが動いているサーバーで、上限内に失敗する」ことを統合テストで確かめるよう求めている。実機の待ちを使わずには確かめられない。`t.Cleanup` が `longDone` を待つので、`t.Errorf` はテスト終了後には走らない。
- 見直し（B-094）: 「4 秒の余裕があり通った」は誤りだった。CI で間欠的に失敗し（B-094）、実機でも 8.4 で、サーバーのセッション削除が非同期なのに直後に数える競合を確認した。実時間の待ちは要るが、短い固定の `SLEEP` ではなく、長い `SLEEP`（60 秒）を `KILL QUERY` で止める形にし、`User sleep` の状態を待ってから `Open` し、残りセッションは期限つきでポーリングする。指摘のうち「固定の短い待ちで不安定になる」は今は当たらない。
- 初出: B-057
- 再出: 0

## R-100 `lockGlobal` の呼び出し側に後始末が分かれている
- 対象: internal/source/source.go の lockGlobal、start、startParallel
- 指摘: `why` の組み立て、接続を閉じる処理、エラーの包み方が 3 か所に分かれ、将来の変更で 3 か所に触れる。
- 却下の理由: 推測で、失敗のシナリオが無い。ロックの取り方は `lockGlobal` に集約済みで、呼び出し側が持つのは接続ごとに違う後始末（単独接続は閉じる、並列は defer でまとめて閉じる）と、`why` の文面（`--no-lock` と `--jobs 1` の違い）だけ。
- 初出: B-057
- 再出: 0

## R-101 `TestMySQL57ZeroDateDefault` のプローブ用 DB の `USE` が、2 つ目のサーバーの管理接続の既定 DB を動かす
- 対象: internal/dump/mysql57_test.go の TestMySQL57ZeroDateDefault（`second.createDB(t, db+"_probe")`）
- 指摘: プローブ後、管理接続の既定 DB がプローブ用 DB になり、後で修飾名なしの文を足すと別の DB に当たる。余分な DB と DROP が増える。
- 却下の理由: 失敗のシナリオが無い（今の `contents` は `db.table` と修飾し、`restore` は `DBName=""` の別接続）。好みの問題。テストに理由を 1 行のコメントで残した。
- 初出: B-066
- 再出: 0

## R-103 `EachRow` の FLOAT の変換で、範囲変数 `b` と関数全体の `err` を再代入している
- 対象: internal/source/source.go の EachRow（`b, err = sqlvalue.ExactFloat(b)`）
- 指摘: 外側の `err` を上書きし、シャドーイングと読み違えやすい。
- 却下の理由: 失敗のシナリオが無い（推測）。`err` は直後に `return` で使うだけで、ループの後は `rows.Err()` を別に呼ぶ。好みの問題。
- 初出: B-059
- 再出: 0

## R-104 `IsFloat` が `Literal` と型名の正規化を二重に持つ
- 対象: internal/sqlvalue/float.go の IsFloat、sqlvalue.go の Literal
- 指摘: 大文字化・trim・`UNSIGNED ` の除去が 2 か所にあり、型の綴りを足すとずれる。
- 却下の理由: 今のずれは無い（推測）。`DatabaseTypeName` が返す綴りは `FLOAT` と `UNSIGNED FLOAT` だけで、どちらも両方が扱う（`TestIsFloat`、`TestLiteral`）。好みの問題。
- 初出: B-059
- 再出: 0

## R-105 `FLOAT` の最大値に対する正確な `DOUBLE` 表記が、サーバーに受け入れられる確証がない
- 対象: internal/sqlvalue/float.go の ExactFloat（範囲外のときの退避）
- 指摘: 17 桁の表記をサーバーが拒否・丸めると、復元が失敗するか値が変わる。
- 却下の理由: 実機で確かめ済み。`TestFloatDoubleRoundTrip` が `MaxFloat32` と `-MaxFloat32` を含む 300 行を、8.0 と 8.4 でビット単位の一致まで通る。`3.4028234663852886e38` は受け入れられ、`3.4028235e38` は拒否されることも 8.4 で確認した（設計書 11 節）。
- 初出: B-059
- 再出: 0

## R-102 `BACKLOG.md` の `# Done` で新しい項目を先頭に置くと、並びの規則が崩れる
- 対象: BACKLOG.md の `# Done` 節（B-066 の位置）
- 指摘: Done 節の並びが完了順か ID 順か不明で、先頭への追加が規則を壊しうる。
- 却下の理由: Done 節は ID 順でも完了順でもなく（B-057 の後に B-056、B-041、B-039 …と続く）、直近の完了を先頭に足す運用になっている。`scripts/backlog.awk` は並びに依存しない。
- 初出: B-066
- 再出: 0

## R-290 `sqlite3` コマンドのテストが、`sqlite3` の有無を確かめる前に MySQL のダンプを作る
- 対象: internal/dump/sqlite_cli_test.go の restoreSQLiteCLI（`exec.LookPath`）
- 指摘: `sqlite3` が無い環境では、DB の作成とダンプをしてから skip するので、skip が遅い。
- 却下の理由: 効率だけの指摘で、失敗のシナリオはない。統合テストは MySQL が有るときだけ動き、無駄になるのは数十ミリ秒。`sqlite3` が無い環境は skip して、CI では失敗にする（B-069 で確定）。
- 初出: B-069
- 再出: 0

## R-291 `compareSQLiteRows` の引数が、名前のない interface になっている
- 対象: internal/dump/sqlite_test.go の compareSQLiteRows
- 指摘: `*sql.DB` か、`cells` と共通の名前付き interface にすべき。
- 却下の理由: 好みの問題。`cells` が同じ形の interface を受けており、それに揃えた。`CLAUDE.md` や linter の規約にない。
- 初出: B-069
- 再出: 0

## R-292 CI の skip 検査の文言が、テストの定数と別に書かれている
- 対象: .github/workflows/integration.yml の Fail if the integration tests were skipped、internal/dump/sqlite_cli_test.go の sqliteCLISkip
- 指摘: 文言を変える、または `-v` を外すと、grep が合わなくなり、skip しても CI が通る。`sqlite3` が無い runner では、入れる手順がない。
- 却下の理由: `MYSQLDANCE_TEST_DSN` の検査（同じ job の既存の仕組み）と同じ方式で、`-v` は同じ job が既に使っている。定数のコメントに CI が grep することを書いた。`ubuntu-latest` に `sqlite3` が無ければ、job が失敗するのが意図した動作。
- 初出: B-069
- 再出: 0

## R-106 `sqlite3` の標準エラー出力が空でないだけで、テストが失敗になる
- 対象: internal/dump/sqlite_cli_test.go の restoreSQLiteCLI（`stderr.Len() > 0`）
- 指摘: 配布元の違う `sqlite3` が正常でも標準エラーに出力すると、テストが誤って失敗する。
- 却下の理由: 推測で、出力する版を示せない。`sqlite3` は失敗した文の後も続けて終了コードが 0 になりうるので、標準エラーを見ないと復元の失敗を握りつぶす（「黙って落とさない」）。実機で 3.46.1 と 3.8.2 は、成功時に何も出さない。
- 初出: B-069
- 再出: 0

## R-107 設計書の【確認済み】と、`BACKLOG.md` の CI の受け入れ条件が食い違う
- 対象: docs/superpowers/specs/2026-11-09-mysqldance-design.md 11 節（B-069）、BACKLOG.md の B-069
- 指摘: CI の結果が無いのに【確認済み】と書いてあり、項目が `todo` のまま。
- 却下の理由: 指摘の時点で、設計書は「CI の `sqlite3` では未実行」と明記し、確認済みは手元の版と Docker の版に限っていた。CI の条件が未達の間は `todo` のまま残し、PR を draft にするのが `impl-backlog` の規則。その後 PR の CI（`sqlite3` 3.46.1）が通ったので、設計書と項目を更新して `done` にした。
- 初出: B-069
- 再出: 0

## R-108 `main.go` の最終エラーが `opt.Log` の nil を考慮していない
- 対象: cmd/mysqldance/main.go の `run`（`opt.Log.Error`）
- 指摘: `dump.Run` は `opt.Log` が nil でも動くのに、呼び出し側が nil のときに panic しうる。
- 却下の理由: `parseArgsTo` は成功時に必ず `Log` を設定する（`TestLogDefaults` 系の `parseLog` が nil でないことを検証している）。`run` の中で `opt` を作り直す経路はなく、失敗のシナリオを示せない。
- 初出: B-087
- 再出: 0

## R-109 最終エラーの書式が `mysqldance: <err>` から構造化レコードに変わり、「メッセージ本文は変えず」に反する
- 対象: cmd/mysqldance/main.go の `run`、BACKLOG.md の B-087
- 指摘: 失敗の出力が平文の 1 行ではなくなり、プレフィックスで grep するスクリプトが壊れる。
- 却下の理由: B-087 の確定した仕様が「`dump.Run` の失敗が `Error` で出る（text / json）」であり、エラーの文面は `error` 属性にそのまま入る。「メッセージ本文」はエラーの文面を指す。変更は README の `--log-format` の行に書いた。
- 初出: B-087
- 再出: 0

## R-110 `failingRun` の `append(extra, ...)` が呼び出し側のスライスと領域を共有する
- 対象: cmd/mysqldance/logflags_test.go の `failingRun`
- 指摘: `extra` に余りの容量があると、呼び出し側の配列を書き換える。
- 却下の理由: `extra` は可変長引数で、呼び出しはすべてリテラルの列。余りの容量を持つスライスを渡す呼び出しはなく、失敗のシナリオを示せない。
- 初出: B-087
- 再出: 0

## R-111 閉じたポート 1 への接続を使うテストが、環境によっては失敗または待つ
- 対象: cmd/mysqldance/logflags_test.go の `failingRun`
- 指摘: プロキシや 127.0.0.1:1 で待ち受けるものがある環境では、テストが不安定になる。
- 却下の理由: サーバーを使わずに `dump.Run` を失敗させる方法として、ループバックの閉じたポートへの接続拒否は即座に返る（このテストは 0.2 秒で終わる）。実際に不安定になる環境を示せない。
- 初出: B-087
- 再出: 0

## R-112 「global read lock released」の保持時間に、接続を閉じる時間が含まれる
- 対象: internal/source/source.go の Close（`lockedAt` から `time.Since`）
- 指摘: ロックを持つ接続を閉じた後に記録するので、`duration` が閉じる時間の分だけ長い。閉じるのが失敗しても「released」と出る。
- 却下の理由: ロックは接続を閉じたときに解除される（サーバー側の動作）ので、閉じた後が解除の時点に最も近い。閉じる時間は ROLLBACK の上限（`closeTimeout`）で抑えられ、ログの値は参考情報で出力ファイルに影響しない。接続の終了が失敗しても、セッションが切れればロックは解除される。誤った値で壊れるものを示せない。
- 初出: B-088
- 再出: 0

## R-113 ロックを取った後の失敗経路で、「released」が出ない
- 対象: internal/source/source.go の start / startParallel（`lockGlobal` の後のエラー経路）
- 指摘: `acquired` の後で `START TRANSACTION` などが失敗すると、対になる `released` が出ない。
- 却下の理由: 失敗はエラーとして必ず返り（黙って落とさない）、`Open` が `sdb.Close()` で全接続を閉じてロックも解除される（R-020）。ロックの直後にサーバー側の障害が起きた場合に限る診断上の不足で、失敗するテストを書けない（その状況を作る手段がない）。B-088 の受け入れ条件は正常系の取得待ちと保持の時間。
- 初出: B-088
- 再出: 0

## R-114 「released」のメッセージと「executing」のログが複数の箇所に書かれている
- 対象: internal/source/source.go の startParallel / Close / lockGlobal
- 指摘: 同じメッセージと Debug の行が呼び出し側ごとにあり、共通のヘルパーにまとめるべき。
- 却下の理由: 好みの問題で、`CLAUDE.md` の規約にない。`released` は 2 か所（直後に解除する場合と Close で解除する場合）で、時点が違う。`simplify` で同じ指摘を検討し、箇所が 3 つだけで得るものが小さいので見送った。
- 初出: B-088
- 再出: 0

## R-115 並列度の独立性のテストが WARN の行しか比べず、Info の行を見ない
- 対象: internal/dump/jobs_determinism_test.go の `warnLines`
- 指摘: Info の行の決定性が確かめられなくなる。`level=WARN` の文字列一致は、ハンドラーの形式に依存する。
- 却下の理由: Info の行（`jobs`、`connections`、`duration`）は並列度や時間で変わるのが仕様で、比べる対象ではない。このテストの目的は出力ファイルと警告の順序（決定性）で、警告は引き続き比べている。ログの形式はテストが自分で作るテキストのハンドラーで固定している。
- 初出: B-088
- 再出: 0

## R-116 `TestLockTimeout` の残りセッションのポーリングが `waitFor` と重複している
- 対象: internal/source/lock_test.go の TestLockTimeout（`PROCESSLIST` を数えるループ）
- 指摘: 期限つきのポーリングが `waitFor` と別に手書きされていて、2 つの待ち方がある。
- 却下の理由: 好みの問題で、`CLAUDE.md` の規約にない。`waitFor` は「カウントが正になるまで」で、ここは「0 になるまで」と向きが逆。共通化には述語を取るヘルパーが要り、1 か所のために過剰。
- 初出: B-094
- 再出: 0

## R-117 `KILL QUERY` が効かないと、後始末が 60 秒待つ
- 対象: internal/source/lock_test.go の TestLockTimeout（`t.Cleanup`）
- 指摘: `KILL` が効かない（権限がない、接続の状態など）と、`<-longDone` が 60 秒ブロックし、ロックが残る。
- 却下の理由: 推測。テストは管理用アカウント（`MYSQLDANCE_TEST_DSN`、`root`）で、自分で開いた接続を `KILL QUERY` するので、権限は足りる。失敗したときは `t.Errorf` で報告し、待ちは 60 秒で終わる（無期限ではない）。
- 初出: B-094
- 再出: 0

## R-118 `test:integration:mysql56` の 2 回目が `TESTFLAGS` を `-run MySQL56` で固定している
- 対象: Taskfile.yml の test:integration:mysql56（MariaDB への 2 回目）
- 指摘: 利用者の `TESTFLAGS=-v` が 2 回目に効かない。名前が `MySQL56` を含まない 5.6 の往復テストは MariaDB に流れず、README の「Tested」の裏が取れなくなる。
- 却下の理由: 確定した仕様（B-095「1 回目は全テストを 8.4 へ、2 回目は 5.6 の往復テストだけを MariaDB へ」）そのもの。`test:integration:postgres` も `TESTFLAGS` を既定の `-run Postgres` で固定していて、同じ作り。5.6 の往復テストの名前は `TestMySQL56*` に揃えてある（Taskfile のコメントに書いた）。`-v` が要るときは 1 回目に効く。
- 初出: B-095
- 再出: 0

## R-119 README の「5.6.51 は証明書を設定すれば TLS 1.2 でつながる」に、テストの裏がない
- 対象: README.md の「MySQL 5.6」節（TLS）
- 指摘: テストにも設計書にも裏がないまま、事実として書いている。
- 却下の理由: 設計書 11 節（B-079）に実機の記録がある（自分で作った CA とサーバー証明書で起動した 5.6.51 に、`--ssl-mode required` と `verify-identity` の両方でハンドシェイクと認証が通った。`openssl s_client` でも TLS 1.2 を確認）。README の文言は「5.6.51 は」と版を限り、「前の版は TLS 1.2 を持たないことがある」と書いている。互換性の表の「Tested」にはしていない。
- 初出: B-095
- 再出: 0

## R-120 `dialectFor` が 5.6.0 から 5.6.3 を、5.6.51 以外として弾かない
- 対象: internal/source/dialect.go の dialectFor
- 指摘: 小数秒（5.6.4 から）や TLS 1.2 を持たない古い 5.6 を黙って受け付け、後で SQL やハンドシェイクのエラーになる。
- 却下の理由: 確定した仕様（B-095「拒否を 5.6 まで緩める」。設計書 11 節の方針 (1)）。5.7 も 5.7.44 以外を版で弾いていない（B-040）。確認した版が 5.6.51 だけであることは README に明記している。エラーは握りつぶされず、そのまま報告される（黙って落とさない）。
- 初出: B-095
- 再出: 0

## R-121 `TestColumnPrivilegesRefused` の後始末が `DROP USER IF EXISTS` から `DROP USER` になった
- 対象: internal/dump/dump_test.go の TestColumnPrivilegesRefused（`t.Cleanup`）
- 指摘: アカウントが既に無いと、後始末がエラーを報告する。
- 却下の理由: 推測。後始末は `CREATE USER` が成功した後にだけ登録され、途中でアカウントを消すコードはない。`DROP USER IF EXISTS` は 5.6 にない（5.7.8 から）ので、5.6 でも通る形にした。既存の `source` パッケージのテストも `DROP USER` を使っている。
- 初出: B-095
- 再出: 0

## R-122 `testUser` が DB 名の乱数部分を切り詰めて、アカウント名が衝突しうる
- 対象: internal/source/itest_test.go の testUser
- 指摘: 12 桁の 16 進数を 7 から 8 桁に切るので、並行する実行でアカウント名が衝突しうる。
- 却下の理由: 衝突のシナリオを示せない（推測）。8 桁の 16 進数は 32 ビットで、同じサーバーで同時に動くテストの数では衝突しない。5.6 のユーザー名の上限は 16 文字で、切らないと `CREATE USER` が失敗することを実機で確認した（R-073 の前提は 5.7 以降）。
- 初出: B-095
- 再出: 0

## R-123 PostgreSQL 向けの索引名の短縮 `pgShortName` を共有パッケージへ移すべき（SQLite と重複）
- 対象: internal/writer/postgres.go の pgShortName
- 指摘: SQLite ライタも `<table>__<index>` を作るのに短縮が PostgreSQL 専用で、B-097 が再利用するなら共有に移す必要がある。
- 却下の理由: 失敗のシナリオを示せない。SQLite には識別子の長さの上限がなく、短縮は不要。B-097 の外部キー制約名も同じ `writer` パッケージの PostgreSQL ライタ内で呼ぶので、移す必要がない。PostgreSQL 以外のターゲットで必要になった時点で移せばよい。
- 初出: B-096
- 再出: 0

## R-124 統合テスト `TestPostgresLongIndexNames` の正規表現が `pgCells` の引用の形に依存する
- 対象: internal/dump/postgres_test.go の TestPostgresLongIndexNames
- 指摘: `pgCells` が名前を `strconv.Quote` した形で返す前提で、変わるとテストが無関係な理由で落ちる。
- 却下の理由: 推測。`pgCells` は文字列のセルを `strconv.Quote` で返すと決めた共有のヘルパーで、他の統合テストも同じ形（`"child__PRIMARY"` など）を比べている。PostgreSQL 16 の実機で、日本語の索引名（`あ` × 20）を含めて通ることを確認した。
- 初出: B-096
- 再出: 0

## R-125 B-096 の項目が `[todo]` のまま、受け入れ条件が未チェックで差分に入っている
- 対象: BACKLOG.md の B-096
- 指摘: コードとテストが入っているのに、状態とチェックボックスが更新されていない。
- 却下の理由: 手順どおり。`impl-backlog` は、完了の記録（チェックと `# Done` への移動）を検証の後、commit の前に、実装と同じ変更に入れる。レビューの時点では途中の状態を書かない（`BACKLOG.md` に実装中の中間状態は書かない）。
- 初出: B-096
- 再出: 0

## R-126 外部キー名の短縮・警告・重複検出の手順と、主キー名の規則が `WriteSchema` と二重になっている
- 対象: internal/writer/postgres.go の WriteConstraints（`used` と `pgShortName(t.Name+"__PRIMARY")`）
- 指摘: 「短縮、警告、持ち主の記録、重複の検出」が `WriteSchema` の索引名の処理とほぼ同じで、主キー名の組み立ても 2 か所にある。ヘルパーに共通化すべき。
- 却下の理由: 失敗のシナリオを示せない（好みの問題）。短縮の規則そのもの（切り方とハッシュ）は `pgShortName` 1 か所にあり、両方がそれを呼ぶ。重複しているのは数行の手順で、衝突の判定の単位が違う（索引はスキーマ全体の `taken`、制約名はテーブルごとの `used`）ので、共通化するとむしろ引数が増える。主キー名の規則が将来変わったら、`TestPostgresForeignKeyNamedLikeThePrimaryKeyIsAnError` が失敗する。
- 初出: B-097
- 再出: 0

## R-127 主キーが出力されることを確かめずに、`<table>__PRIMARY` を予約している
- 対象: internal/writer/postgres.go の WriteConstraints
- 指摘: `WriteSchema` が主キーを出力しない仕様に変わると、外部キーが不要に失敗する。
- 却下の理由: 推測。今の `WriteSchema` は、主キーが出力できない列を使うときにエラーで止まる（`the primary key uses a column that is not output`）ので、成功した実行では主キーは必ず出力される。仕様が変わったときは、上のテストが失敗して気づく。
- 初出: B-097
- 再出: 0

## R-128 統合テスト `TestPostgresLongForeignKeyName` が `pgCells` の `search_path` に依存している
- 対象: internal/dump/postgres_test.go の TestPostgresLongForeignKeyName
- 指摘: `pgCells` が `search_path` を設定しなければ、`current_schema()` が `public` になって 0 行になる。
- 却下の理由: 確認済み。`pgCells` は先頭で `SET search_path` を設定する（postgres_test.go の pgCells）。統合テストは MySQL 8.0 と 8.4 の両方で、PostgreSQL 17 に対して通った（`task test:integration`）。
- 初出: B-097
- 再出: 0

## R-129 `naming.DataFile` などの単独関数は、表の一覧を知らないので実行時と違う名前を返しうる
- 対象: internal/naming/naming.go の SchemaFile / TriggersFile / ConstraintsFile / DataFile / DataFileParts
- 指摘: 別の表が長いと実行では DB 部分が短縮されるが、1 表だけの `Plan` を作るこれらの関数は短縮していない名前を返す。
- 却下の理由: 本番のコードはこれらを呼ばない（`internal/dump` は一覧から作った `Plan` だけを使う）。使うのはテストで、上限以内の短い名前だけを渡している。上限を超える名前は `Plan` を直接使う（`plan_test.go`）。失敗するシナリオが本番に無い。
- 初出: B-101
- 再出: 0

## R-130 短縮前の仮の名前（1 ファイルの名前）も `seen` に登録されるので、分割された表で大文字小文字の衝突を誤検出しうる
- 対象: internal/dump/dump.go の dumpDB（`claim(seen, dataNames[i], ...)`）
- 指摘: 分割された表では書かれない 1 ファイルの名前を `claim` するので、別 DB の同じ小文字の名前と衝突して誤ってエラーになる。
- 却下の理由: B-101 より前からの設計（仮の名前を先に登録し、パート名は後から登録する）で、この項目の変更ではない。短縮した名前は 16 桁のハッシュを含むので、実際に別の名前と小文字まで一致することは現実には起きない。誤検出は安全側（余計なエラー）で、データは壊れない。
- 初出: B-101
- 再出: 0

## R-131 `TableComponent` が呼ぶたびにエスケープと SHA-256 をやり直す
- 対象: internal/naming/plan.go の TableComponent
- 指摘: 同じ表に対して `TableShortened`・`DataFile`・警告で何度も計算するので、`NewPlan` で 1 回にまとめるべき。
- 却下の理由: 好みの問題。1 表あたり数回、短い文字列の SHA-256 で、実行時間は DB の読み出しに比べて無視できる。キャッシュを足すと `Plan` が状態を持ち、並列の `writeTable`（複数の goroutine が同じ `Plan` を読む）で排他が要る。
- 初出: B-101
- 再出: 0

## R-132 トリガーのテストの正規表現が 2 つのパッケージで重複し、呼ぶたびにコンパイルする
- 対象: internal/source/triggers_test.go の TestTriggers、internal/dump/triggers_test.go の TestTriggersRoundTrip
- 指摘: 名前が囲まれていてもいなくても合う正規表現が 2 パッケージに複製されている。`indexOf` が呼ぶたびにコンパイルする。共通のテスト用ヘルパーにすべき。
- 却下の理由: 好みの問題。2 パッケージのテストは互いに import せず、共有のテスト用パッケージも無い（`isMySQL57` も両方に別々にある）。コンパイルは 1 回の実行で 5 回以下で、無視できる。
- 初出: B-106
- 再出: 0

## R-133 5.7 の修飾付きトリガー名（B-107）があるのに、5.7 の出力を「正しい」と書いている
- 対象: BACKLOG.md の B-106 の結果
- 指摘: 修飾付きの名前が復元できない既知の欠陥があるのに、5.7 のトリガーの出力は正しいと記録している。README の互換性の表との整合も確認すべき。
- 却下の理由: B-106 が確かめたのは、書いたとおりに返る名前（囲み無し）が復元できることで、修飾付きの名前は別の条件（B-107）。結果の文に両方を書き分けてある。README の互換性の表は 5.7 のトリガーを個別のマスにしておらず、変更していない。
- 初出: B-106
- 再出: 0

## R-134 読み取りタイムアウトのヒントが、サーバーが接続を切った場合にも出る
- 対象: internal/source/source.go の Open（`errors.Is(err, mysql.ErrInvalidConn)` でヒントを足す箇所）
- 指摘: `KILL`・`wait_timeout`・再起動でもドライバは `ErrInvalidConn` を返すので、タイムアウトが起きていないのに「read timeout 内に応答しなかったかも」と出て、誤解させる。
- 却下の理由: ドライバは読み取りタイムアウトを `ErrInvalidConn` にまとめて返し、原因を区別できない（ログに `i/o timeout` を出すだけ）。ヒントは「may」と留保し、`--read-timeout` を指定したときだけ付く。何も付けないと、原因の分からない `invalid connection` だけが残る（受け入れ条件「指定時間で失敗する」を使い手が確かめられない）。経過時間での推定は、同じ条件で誤る上に脆い。
- 初出: B-015
- 再出: 3（B-108 の 2 回目のレビューでも、範囲を `Open` の後の全ての読み出しに広げたことへの同じ指摘。検討済みで、他の原因（`KILL`・`wait_timeout`）でも付くが「may」で留保する。経過時間の測定は、読み出しごとに時計を持つ割に、`wait_timeout` との区別にならない。）
- 再出（内訳）: 2（接続の確立中に起きた `ErrInvalidConn` へのヒントとして。Open のコメントに「may」の理由は書いてある。B-108: `Open` の後の読み出しにも同じヒントを付けたときの同じ指摘。`internal/source/connect.go` の `withReadTimeoutHint` のコメントに R-134 を書いた）

## R-135 `--read-timeout` が `--lock-timeout` より短い組み合わせを起動時に拒否・警告すべき
- 対象: cmd/mysqldance/main.go の parseArgsTo（`--read-timeout` の検査）
- 指摘: `--lock-timeout 60s --read-timeout 10s` を許すと、ロック待ちが 10 秒で原因の分からない接続エラーになる。
- 却下の理由: 確定した仕様（B-015）は「README に書く」で、`--read-timeout` は文の種類を問わず「応答を 1 回待つ時間」の上限という単純な意味を保つ。組み合わせの検査は `--lock-timeout 0`（サーバー任せ）との関係も決めることになり、別の仕様。README のフラグ表に、`--lock-timeout` より短くしないよう書いてある。
- 初出: B-015
- 再出: 1（フラグの定義にコメントを足した）

## R-136 `TestOpenConnectTimeout` が到達できないアドレスの扱いにより skip し、接続タイムアウトを検証できない環境がある
- 対象: internal/source/timeout_test.go の TestOpenConnectTimeout
- 指摘: TEST-NET-1 を即座に拒否する環境では skip され、`mc.Timeout` の代入を消してもスイートが通る。
- 却下の理由: skip は意図した動作（拒否する環境では待ちが起きず、検証する対象が無い）。接続の確立全体に効く `ConnectTimeout` は、無応答のサーバーを使う TestOpenConnectTimeoutCoversHandshake が決定的に検証している。
- 初出: B-015
- 再出: 0

## R-137 既定の読み取りタイムアウト 0 がフラグの箇所に直書きで、接続側は定数になっている
- 対象: cmd/mysqldance/main.go の `--read-timeout` の定義
- 指摘: `DefaultConnectTimeout` は定数なのに、読み取り側の既定は 0 の直書きで、2 か所に分かれる。
- 却下の理由: 好みの問題（`CLAUDE.md` や linter の規約に無い）。0 は「制限なし」という値そのもので、既定として選んだ理由（正常な読み出しを打ち切らない）は、フラグの定義の直前のコメントと `Config.ReadTimeout`・`DefaultConnectTimeout` のコメントに書いてある。
- 初出: B-015
- 再出: 0

## R-138 `pingWithin` が `cctx.Err() != nil` で時間切れと判定するので、期限の直前に別の理由で失敗すると誤って時間切れと報告する
- 対象: internal/source/source.go の pingWithin
- 指摘: 認証の拒否が期限とほぼ同時に起きると「接続タイムアウト」と報告される。`errors.Is(err, context.DeadlineExceeded)` で判定すべき。
- 却下の理由: 期限と同じミリ秒に別の失敗が重なる偶然が必要で、起きても 1 回の誤った文言に留まる（元のエラーは `%w` で残る）。ドライバは接続の確立中に ctx が切れると、ctx のエラーではなく `ErrInvalidConn` を返しうるので、`errors.Is` に変えると本物のタイムアウトを見逃す恐れがある（TestOpenConnectTimeoutCoversHandshake が見ているのは、この経路の文言）。
- 初出: B-015
- 再出: 2

## R-139 `mc.Timeout` / `mc.ReadTimeout` を無条件に代入するので、ドライバの既存の設定を 0 で上書きする
- 対象: internal/source/source.go の Open（`mc.Timeout, mc.ReadTimeout = ...`）
- 指摘: DSN の `timeout=` などで設定済みの値を、新しいフィールドの 0 が消す。
- 却下の理由: 事実と違う。`mc` は同じ関数の中で `mysql.NewConfig()` から作り、DSN を読まないので、上書きされる既存の値が無い。0 は「制限なし」で、README とフィールドのコメントに書いてある。
- 初出: B-015
- 再出: 0

## R-140 ヒント、ping のタイムアウト、停止したサーバーでの `--read-timeout` がテストされていない
- 対象: internal/source/timeout_test.go
- 指摘: フラグ解析のテストだけで、`ErrInvalidConn` のヒント、ping のタイムアウトのエラー、停止したサーバーでの挙動は検証されていない。
- 却下の理由: 事実と違う。TestOpenReadTimeout（応答しないサーバー、ヒントの文言、所要時間）、TestOpenConnectTimeoutCoversHandshake（挨拶を返さないサーバー、`--read-timeout` 無し）、TestOpenConnectTimeout（到達できないアドレス）が、どれも失敗を先に確かめてから書いてある。
- 初出: B-015
- 再出: 0

## R-141 `fileStream.add` の行のハッシュと `keyHash` の行の連結が重複している
- 対象: internal/datafile/stream.go の fileStream.add / internal/datafile/datafile.go の keyHash
- 指摘: 「フィールドを `,` でつなぐ」ループが 2 か所にあり、片方だけ変わるとずれる。共通の関数にすべき。
- 却下の理由: 2 つのハッシュは対象のバイト列が違う（`keyHash` は括弧なし、`add` は `(` と `)` 付き）。しかも `add` は書き込みとハッシュと長さの計算を同じループで行うのが、割り当てを減らす（B-017）仕組みそのもの。共通化すると 2 回走査するか、コールバックが要る。ずれは、`TestStreamMatchesInMemoryOutput`（旧実装との出力の比較）と `TestKeyHashMatchesFNV`（`hash/fnv` との比較）が検出する。`)` をハッシュから外す変更を入れると前者が落ちることを確かめた。
- 初出: B-017
- 再出: 0

## R-142 `fileStream.add` が途中の `WriteString` のエラーを見ない
- 対象: internal/datafile/stream.go の fileStream.add
- 指摘: フィールドの書き込みのエラーを捨て、最後の `)` の書き込みだけ確かめている。`bufio.Writer` でなくなると、書き込みの失敗を見逃す。
- 却下の理由: `f.bw` は具体型の `*bufio.Writer` で、最初のエラーを保持し、以降の書き込みはそのエラーを返す（標準ライブラリの仕様）。最後の書き込みで必ず見える。型が変わる将来の変更は、コンパイルの時点では気づかれないが、コメントに前提を書いてある。失敗のシナリオは、今のコードでは示せない。
- 初出: B-017
- 再出: 0

## R-143 `f.size += n + 2` の `2` と `n` の初期値の `2` が紛らわしい
- 対象: internal/datafile/stream.go の fileStream.add
- 指摘: `n` の初期値の `2` は括弧、`+ 2` は区切り（`,\n` / `;\n`）で、読み違えると `MaxInsertBytes` の区切りが動く。
- 却下の理由: 好みの問題（コメントの書き方）。動作は旧実装（`len(text) + 2`）と同じで、`MaxInsertBytes` の区切りは `TestStreamMatchesInMemoryOutput` が旧実装と比べている。理由を 1 行のコメントで足した。
- 初出: B-017
- 再出: 0

## R-144 `fileStream.add` のハッシュを `hash/fnv` と直接比べるテストがない
- 対象: internal/datafile/stream_test.go / bench_test.go
- 指摘: `add` の行のハッシュは、旧実装との出力の比較でしか確かめられていない。`)` を落とすなどの誤りを見逃すかもしれない。
- 却下の理由: 事実と違う。`)` をハッシュから外す変更を入れて `go test ./internal/datafile` を実行すると、`TestStreamMatchesInMemoryOutput/defaults` が落ちる（B-017 で確認した）。`legacyWriteStatements` は `hash/fnv` を使う旧実装そのもの。
- 初出: B-017
- 再出: 0

## R-145 型名の写像表がドライバの名前と合うかは、統合テストを実行しないと分からない
- 対象: internal/source/source.go の catalogTypeNames
- 指摘: 写像表の名前がドライバの `DatabaseTypeName` と違うと、`sqlvalue.Literal` が黙って別の分岐に進み、出力が変わる。
- 却下の理由: 推測ではなく確認済み。`TestTableInfoColumnTypes` が全型の列を持つ表で、写像の結果と `columnTypes`（ドライバの名前）を列ごとに比べる。MySQL 8.0 / 8.4 と MariaDB 10.11 で通った（B-019）。このテストで TEXT / BLOB が 4 つの大きさとも 1 つの名前になることも見つかり、写像に反映した。
- 初出: B-019
- 再出: 0

## R-146 `tableListed` は不要な状態で、DB 名をキーにすべき
- 対象: internal/source/source.go の Snapshot.tableList / tableListed
- 指摘: 将来 `s.name` を `use` を通さずに書き換えると、古い一覧を返す。
- 却下の理由: 推測。`s.name` を書き換えるのは `use` だけで、そこで一覧を捨てる（`TestListTablesFollowsUse`）。空の一覧を「未取得」と区別するのに `tableListed` が要る。
- 初出: B-019
- 再出: 0

## R-147 `catalogTypeName` の整数の型の一覧が写像表と二重になっている
- 対象: internal/source/source.go の catalogTypeName の switch
- 指摘: 整数の型を写像表に足して switch に足し忘れると、UNSIGNED の接頭辞が付かない。
- 却下の理由: 仮定の話で、今の失敗は示せない。整数の型は固定（5 種類）で、`TestCatalogTypeName` と `TestTableInfoColumnTypes`（UNSIGNED と ZEROFILL の列）が全部を確かめる。
- 初出: B-019
- 再出: 0

## R-148 `tableColumns` が、写像にない型があるとき捨てる結果も作る
- 対象: internal/source/source.go の tableColumns
- 指摘: 1 列でも写像にないと全体を `LIMIT 0` に戻すので、先に作った結果が無駄になる。
- 却下の理由: 好みの問題。無駄は列数に比例する割り当て 1 回で、`LIMIT 0` の往復に比べて無視できる。全体を戻すのは確定した仕様（黙って別の名前にしない）。
- 初出: B-019
- 再出: 0

## R-149 `viewForeignRefs` の文字列探索が、大文字小文字だけが違う DB 名や別名・リテラルで偽の警告を出す
- 対象: internal/source/dialect.go の viewForeignRefs
- 指摘: `Sales` と `sales` が両方ある大文字小文字を区別するサーバーで、自分の DB の修飾子が他方に一致する。別名や文字列リテラルでも一致する。
- 却下の理由: 結果は警告が 1 件増えるだけで、出力（ファイル）も順序も変わらない。大文字小文字を区別せずに探すのは、`lower_case_table_names=2` の定義の綴り違いで参照を見落とさないための確定した仕様で、`viewRefs` と同じ（R-062）。大文字小文字だけが違う 2 つの DB を持つ構成は稀。コメントに書いた。
- 初出: B-023
- 再出: 0

## R-150 `viewTableUsage` の `TABLE_SCHEMA = ?` の照合順序が、サーバーの DB 名の大小の扱いと違いうる
- 対象: internal/source/dialect.go の viewTableUsage
- 指摘: `lower_case_table_names=0` で `pr` と `PR` があるとき、同じ DB と見なされ、警告もビューの依存も誤る。
- 却下の理由: この比較は B-023 より前（`TABLE_SCHEMA = ?`）からある挙動で、この項目の変更ではない。誤りの影響は警告の見落としと、自分の DB のビュー名に一致するときだけの依存の追加で、出力の欠落や破損はない。実機で再現できておらず（推測）、そのようなサーバー構成は想定外。
- 初出: B-023
- 再出: 0

## R-151 別の DB を読むビューの警告が、ファイル名の順序にかかわらず常に出る
- 対象: internal/writer/mysql.go の WriteSchema
- 指摘: 参照先が先に復元される順序でも警告が出て、雑音になる。
- 却下の理由: 確定した仕様。復元先に何があるかは `mysqldance` には分からず、参照先がダンプに含まれない場合や復元先にだけある場合と区別できないため、常に出す（設計書 11 節の B-023【決定】、`TestViewReadingAnotherDatabase` の「sorts first」）。
- 初出: B-023
- 再出: 0

## R-152 別の DB を読むビューの警告が MySQL ライタだけにあり、SQLite / PostgreSQL では黙って落ちる
- 対象: internal/writer/mysql.go の WriteSchema と `schemafile.View.Reads`
- 指摘: 他のライタが `Reads` を見ないので、警告なしにビューが壊れる。
- 却下の理由: 前提が事実と違う。SQLite と PostgreSQL のライタはビューを変換して出力する（B-062 / B-064）が、別の DB を読むビュー（`Reads` が空でないもの）は、共通の `writeViews`（internal/writer/sqliteview.go）が `view ... is not output: it reads another database (...)` という警告つきで落とす。黙って壊れるのではなく、壊れるビューは出力に存在しない。
- 初出: B-023
- 再出: 0

## R-153 `schemaNames` が DB ごとに `SCHEMATA` を引き、ビュー × DB 名の探索になる
- 対象: internal/source/dialect.go の viewDefinitions / schemaNames
- 指摘: 数千の DB があるサーバーで、DB ごとに全件の一覧を引き、O(ビュー数 × DB 数) の探索になる。
- 却下の理由: 効率だけの指摘で、失敗のシナリオはない。問い合わせは MariaDB / 5.7 / 5.6 で、ビューがある DB ごとに 1 回。想定の規模（MVP は小さなサーバー）の外で、`Snapshot` に一覧を持たせると `Use` で捨てる状態が増える（R-007 と同じ理由）。
- 初出: B-023
- 再出: 0

## R-154 `Sys` など、システムスキーマと同じ名前の利用者の DB が警告から外れる
- 対象: internal/source/dialect.go の systemSchemas
- 指摘: 利用者の DB がシステムスキーマと同名だと、警告が出ない。
- 却下の理由: `mysql` / `sys` / `information_schema` / `performance_schema` はサーバーが持つ名前で、同名の利用者の DB を作ることはできない（作れても、それはサーバーのものと同じ DB）。失敗のシナリオを示せない。
- 初出: B-023
- 再出: 0

## R-155 `foreign` の結果が `viewDep` を流用し、`ref` が名前でなく DB 名の意味になる
- 対象: internal/source/dialect.go の viewDeps と viewDep
- 指摘: 別の型か、ビュー → 並べた名前の map の方が分かりやすく、`Views()` のループも減る。
- 却下の理由: 好みの問題で、失敗のシナリオはない。`viewDep` と `viewDeps` のコメントに、`foreign` では `ref` が DB 名だと書いてある。呼び出しは `Views()` の 1 か所だけ。
- 初出: B-023
- 再出: 0

## R-156 パスワードファイルの警告が `--log-level error` で隠れる
- 対象: cmd/mysqldance/main.go の readPasswordFile
- 指摘: CI でよくある `--log-level error` だと警告が出ず、README も常に出るように読める。
- 却下の理由: 警告は全て `WARN` 記録で、`error` が隠すことは README の `--log-level` の行と「Warnings」節に明記済み（他の警告と同じ扱い）。パスワード用だけレベルを迂回する仕様は確定していない。README は「常に出る」とは書いていない。
- 初出: B-024
- 再出: 0

## R-157 警告が引数解析の副作用で出る。`readPasswordFile` が読みとログを兼ねる
- 対象: cmd/mysqldance/main.go の parseArgsTo / readPasswordFile
- 指摘: `parseArgs` だけを呼ぶ検証や将来の dry-run でも警告が出る。モードを返して `run()` でログすべき。
- 却下の理由: 失敗のシナリオが推測のみ（dry-run や validate モードは存在しない）。パスワードの読み込みは今も `parseArgsTo` の中にあり、同じ場所で警告するのが最も単純。`parseArgsTo` がロガーを作る箇所はここだけで、`run()` へ移すと読み込みを分ける必要が出る。
- 初出: B-024
- 再出: 0

## R-158 `Stat` の失敗を握りつぶす。書き込み権限は見ない。FIFO・ディレクトリのテストがない
- 対象: cmd/mysqldance/main.go の readPasswordFile、main_test.go の TestParseArgsPasswordFileMode
- 指摘: `Stat` が失敗すると検査が黙って飛ぶ。グループ・他人が書けるファイルを検査しない。`/dev/fd/N` などのテストがない。
- 却下の理由: 開いた直後のファイルの `Stat` が失敗するのは実際には起きず、失敗してもパスワードの読み込み（本体）は続き、データは落ちない（「黙って落とさない」は出力データの話）。読み取りビットだけを見るのは B-024 で確定した仕様（受け入れ条件は「読める」）。存在しないファイルは `TestParseArgsInvalid` の "missing password file" で、ディレクトリは `ReadAll` のエラーで失敗する。`/dev/fd/N` の誤警告は再現するシナリオを示せない（パイプはオーナーのみ 0600）。
- 初出: B-024
- 再出: 0

## R-159 `:main` の push で arm64 を実行せず、`:main-<arch>` の途中のタグが残る
- 対象: .github/workflows/image.yml の Smoke test と Push :main
- 指摘: arm64 のイメージは実行して確かめないまま push される。`:main-amd64` / `:main-arm64` が ghcr に残る。
- 却下の理由: arm64 の実行には QEMU が要り、イメージはビルド済みの静的バイナリを COPY するだけ（アーキテクチャごとに goreleaser が `GOARCH` を指定して作る）。壊れる具体的なシナリオを示せない。途中のタグが残るのは、OSS 版の goreleaser に `--nightly` が無いための設計（B-028 の確定した仕様に記載）。
- 初出: B-028
- 再出: 0

## R-161 tag.yml のイメージに smoke test が無い
- 対象: .github/workflows/tag.yml
- 指摘: タグのリリースで push するイメージを、実行して確かめていない。
- 却下の理由: 同じ Dockerfile と設定のイメージを、ブランチと `main` で毎回ビルドして `--version` を実行している（image.yml）。タグ専用の確認を足す具体的な失敗シナリオを示せない。
- 初出: B-028
- 再出: 0

## R-162 Dockerfile に `WORKDIR` / `VOLUME` が無く、相対パスの出力先が書けない
- 対象: Dockerfile
- 指摘: nonroot（uid 65532）で動くので、マウントの権限や相対パスの `-o` で失敗する。
- 却下の理由: distroless では書き込み可能なディレクトリを用意するのに追加の手間（`COPY --chown`）が要り、マウントの権限は利用者の環境による。README に「uid 65532 が書けるディレクトリを渡す」と明記し、例は絶対パスにしている。
- 初出: B-028
- 再出: 0

## R-163 BACKLOG の `:main-<arch>` の設計が goreleaser の設定と食い違う
- 対象: BACKLOG.md の B-028、.goreleaser.yaml
- 指摘: 設定にアーキテクチャ別のタグが無い。
- 却下の理由: `goreleaser release --snapshot` は `dockers_v2` の設定からアーキテクチャ別のイメージ（`<tag>-amd64` / `<tag>-arm64`）をローカルに作る。実機で確かめた（`docker run` で `--version` も確認）。
- 初出: B-028
- 再出: 0

## R-164 `extsort` の `mergePass` が、失敗したとき group の所有を呼び出し先に渡す（壊れやすい不変条件）
- 対象: internal/extsort/extsort.go の mergePass と mergeRuns
- 指摘: `mergeRuns` は失敗しても group の塊を全て削除するので、後で group を再利用すると二重に削除する。マージの途中で失敗するテストが無い。
- 却下の理由: 失敗のシナリオを示せない（レビュー自身が、経路を追っても具体的な失敗は見つからなかったと書いている）。`Remove` は何度呼んでも安全で、`out` は先に `s.runs` へ入れるので `Close` が消す。所有の取り決めは `mergePass` のコメントに書いた。
- 初出: B-045
- 再出: 0

## R-165 `--sort-memory=`（空）が使い方のエラーにならず、既定値になる
- 対象: cmd/mysqldance/main.go の `--sort-memory` の解析
- 指摘: 空の値は黙って 64MiB になり、「黙って落とさない」に反する。
- 却下の理由: `--file-mode` と `--dir-mode` が同じ扱い（空は未指定）で、フラグの規約として揃えた。不正な値（単位の誤り、1MiB 未満、負数）は全て使い方のエラーになる。丸めるのは未指定を表す空文字だけで、データを落とさない。コメントに R-165 を書いた。
- 初出: B-045
- 再出: 0

## R-166 `dumpDB` のルーチンの処理がトリガーの処理のコピーになっている
- 対象: internal/dump/dump.go の dumpDB（`writer.RoutineWriter` と `writer.TriggerWriter` の分岐、claim と書き出し）
- 指摘: 読む、ライタの型を確かめる、オブジェクトごとに警告する、nil にする、の並びが重複している。3 つ目の種類（B-048 のイベント）で 3 つ目のコピーになる。
- 却下の理由: 失敗のシナリオを示せない（好みの問題）。種類ごとに警告の属性（`table` / `trigger` と `routine` / `type`）、ファイル名、ライタのインターフェースが違い、共通化するとコールバックだらけになる。2 つの間の重複は短く、`dumpDB` の分割は B-050 で扱う。
- 初出: B-047
- 再出: 0

## R-167 ルーチンの種類の検査が `source.Routines` と `schemafile.WriteRoutines` の両方にある
- 対象: internal/source/routines.go の Routines、internal/schemafile/routines.go の WriteRoutines
- 指摘: 同じ検査が 2 か所にあり、メッセージが違う。許す種類を変えるときに両方を直す必要がある。
- 却下の理由: 失敗のシナリオを示せない。`source` の検査は未対応の種類（MariaDB のパッケージ）を黙って落とさないため、`schemafile` の検査は `DROP` / `CREATE` の文を作るときに種類を文に入れてよいと保つため。層が別で、どちらか一方だけでも誤った入力は止まる。`TestWriteRoutinesRefusesUnknownType` が確かめている。
- 初出: B-047
- 再出: 0

## R-168 `showCreateStatement` の `kind` を SQL に連結している
- 対象: internal/source/triggers.go の showCreateStatement
- 指摘: `"SHOW CREATE "+kind` は呼び出し側が定数を渡す前提で、将来の呼び出しで注入になりうる。
- 却下の理由: 失敗のシナリオを示せない。呼び出しは `"TRIGGER"` の定数と、`Routines` が `PROCEDURE` / `FUNCTION` に絞った値だけで、利用者の入力は入らない。`SHOW CREATE` の種類名は `?` で渡せない。メソッドは非公開で、コメントに定数を渡すと書いた。
- 初出: B-047
- 再出: 0

## R-169 ルーチン用に書き換えたコメントが長い行になった
- 対象: internal/naming/plan.go の IsOwned のコメント、internal/source/triggers.go の showCreateTrigger のコメント
- 指摘: コメントが長くなり、`showCreateTrigger` のコメントから「列は名前で選ぶ」の説明が消えた。
- 却下の理由: 好みの問題で、`CLAUDE.md` や linter の規約にない（`golangci-lint` は通っている）。列の説明は共通の `showCreateStatement` のコメントに残っている。
- 初出: B-047
- 再出: 0

## R-170 イベントの `SET TIME_ZONE` を、最後に `+00:00` へ戻さない
- 対象: internal/schemafile/events.go の WriteEvents
- 指摘: 最後のイベントのタイムゾーンがセッションに残り、後続の文が非 UTC で動く。名前のゾーンは復元先にゾーン表がないと失敗する。
- 却下の理由: 失敗のシナリオを示せない。後続の文は無い（ファイルの末尾は `DELIMITER ;` だけ）。他のファイルは各自のヘッダーで `SET TIME_ZONE='+00:00'` を先頭に流すので、続けて復元しても持ち越されない。`sql_mode` もルーチン・トリガーで戻していない。名前のゾーンの前提は README の Events 節に書いてある。
- 初出: B-048
- 再出: 0

## R-171 `dumpDB` が、ライタがイベントを書けるかを見る前にイベントを読む
- 対象: internal/dump/dump.go の dumpDB（snap.Events）
- 指摘: `EventWriter` でないライタでも `SHOW CREATE EVENT` を 1 件ずつ実行し、読めないイベントがあると警告ではなくエラーで止まる。
- 却下の理由: トリガーとルーチンの処理と同じ並びで、台帳 R-166 と同じ理由（種類ごとの共通化は B-050 で扱う）。読めないものを警告に落とさず止めるのは、「黙って落とさない」の安全側の挙動。
- 初出: B-048
- 再出: 0

## R-172 `showCreateColumns` が NULL と空文字を区別しない
- 対象: internal/source/triggers.go の showCreateColumns
- 指摘: `time_zone` が NULL でも空文字になり、原因が分かりにくい。
- 却下の理由: 失敗のシナリオを示せない。NULL の `time_zone` は空文字になり、`WriteEvents` が「time zone がない」というエラーで止める（`TestWriteEventsRefusesNoTimeZone`）。黙って落ちない。文の列だけが NULL を権限の不足として扱うのは、その列だけが権限で NULL になるため。
- 初出: B-048
- 再出: 0

## R-173 イベントのファイルの古いものが、名前の短縮で残る
- 対象: internal/dump/dump.go のイベントファイルの出力と古いファイルの削除
- 指摘: データベース名が短縮される場合、`isOwned` を通らない削除経路で前回のイベントのファイルが残り、削除したイベントが復元で戻る。
- 却下の理由: 削除の経路は `removeStale` の 1 つで、`Plan.IsOwned` が短縮の有無どちらの形も認識する（`TestPlanShortensLongDatabaseForAllFiles`）。イベントのファイルは `TestEventsFile` と `TestNoEventsNoFileAndStaleFileRemoved`（統合）で確かめている。`isOwned` を通らない経路は無い。
- 初出: B-048
- 再出: 0

## R-174 `table dumped` が、後続の検査が終わる前に出る
- 対象: internal/dump/dump.go の writeTable（`table dumped`）
- 指摘: 部品の名前の衝突や他のテーブルの失敗で、そのあと実行が失敗しても、`table dumped` は出てしまう。
- 却下の理由: 確定した仕様（B-053 の前提）。`table dumped` は進捗で、書き終えた順に出る。仮の名前で書いた時点を指し、入れ替えの前であることは README の「Progress」節に書いた。失敗した実行には `database dumped` が出ない（`TestProgressLogNotDoneOnFailure`）ので、完了の印にはならない。
- 初出: B-053
- 再出: 0

## R-175 `dumpDB` が集計を出力引数で返している
- 対象: internal/dump/dump.go の dumpDB（`tot *dbTotals`）
- 指摘: 戻り値で返すほうが、契約が明示的になる。
- 却下の理由: 好みの問題。呼び出し側は成功したときだけ読み、`dumpDB` は `seen`・`plans` を既に出力引数で渡している。`return err` が 30 近くあり、戻り値に変えると本項目と関係のない差分が膨らむ（段階ごとの関数に分ける B-050 で扱う）。
- 初出: B-053
- 再出: 0

## R-176 DB の `duration` が、テーブルの `duration` の合計と一致しない
- 対象: internal/dump/dump.go の Run（`database dumped`）
- 指摘: DB の所要時間にスキーマ・ルーチンなどの読み出しが入るので、テーブルの合計と比べられない。
- 却下の理由: 仕様どおり（DB の開始から終了まで）。並列のテーブルの時間は重なるので、合計と一致する必要はない。README の「Progress」節に、DB の `duration` にスキーマの読み出しが含まれることを書いた。
- 初出: B-053
- 再出: 0

## R-177 `countingFile` が、元のライタの他のメソッドを隠す
- 対象: internal/dump/dump.go の countingFile
- 指摘: 将来、書き出し側が `io.StringWriter` などの任意のインターフェースへ型アサーションすると、黙って遅い経路になる。
- 却下の理由: 失敗のシナリオを示せない（推測）。`NewRowWriter` が受け取るのは `io.WriteCloser` で、`internal/writer`・`internal/datafile`・`internal/dump` に型アサーションは無い（`rg` で確認した）。
- 初出: B-053
- 再出: 0

## R-178 `extraFiles` が `planFiles` と `writeExtraFiles` で 2 回評価される
- 対象: internal/dump/dump.go の extraFiles / planFiles / writeExtraFiles
- 指摘: 名前の確保と書き出しで別々に評価されるため、将来どちらかだけ条件を変えると、確保していないファイルを書く、または確保して書かないことになる。
- 却下の理由: 失敗のシナリオを示せない（推測）。`extraFiles` は同じ入力（ライタ、`schema`、`plan`）だけに依存する純粋関数で、両者は同じ値を見る。関数のコメントにその旨を書いた。評価のコストは DB ごとに数個のクロージャで無視できる。
- 初出: B-050
- 再出: 0

## R-179 `dumpDB` の分割で `plans[db]` が `planFiles` の成功後にしか入らない
- 対象: internal/dump/dump.go の dumpDB（`plans[db] = plan`）
- 指摘: 名前の衝突で失敗したとき、以前は入っていた `plans` の要素が無くなる。
- 却下の理由: `Run` は `dumpDB` のエラーですぐに返り、`plans` を読むのは全 DB の書き出しが終わった後だけ（`ownedEntries` と `removeStale`）。失敗後に `plans` を使う経路は無く、挙動と出力は変わらない。`dumpDB` にコメントを書いた。
- 初出: B-050
- 再出: 0

## R-180 ライタの対応の確認が `readSchema` と `extraFiles` の 2 か所にある
- 対象: internal/dump/dump.go の readSchema / extraFiles
- 指摘: 「ライタが対応していて、中身がある」という判断が 2 か所に分かれ、種類を足すと両方を直す必要がある。
- 却下の理由: 失敗のシナリオを示せない（好みの問題）。`readSchema` の役割は読んだものを落として警告すること、`extraFiles` の役割はファイルの一覧で、問いが違う。分けたままでも、片方を直し忘れたとき、警告が出るのに書かれる（またはその逆）ことは、既存のテストが捕まえる。R-166 と同じ理由で、共通化するとコールバックだらけになる。
- 初出: B-050
- 再出: 0

## R-181 `readSchema` / `writeTables` / `writeExtraFiles` が `Options` を丸ごと受け取る
- 対象: internal/dump/dump.go の readSchema、writeTables、writeExtraFiles
- 指摘: 必要なのは `Log`、`Writer`、`OutDir` だけで、引数が広く、`writeTables` は 9 個になる。
- 却下の理由: 保守性の好みで、失敗のシナリオが無い。この項目は挙動を変えない分割に限る。（B-051 は 2 つのグローバル変数を `Options` / `Config` のフィールドにする項目で、この引数の絞り込みは受け入れ条件に含まれず、扱っていない。）
- 初出: B-050
- 再出: 0

## R-182 `Options.FileWriter` が公開フィールドである、`LargeTableRows` を全リーダーに持たせる、`LargeTableRows` に 0 を指定できない
- 対象: internal/dump/dump.go の Options.FileWriter、internal/source/connect.go の Open（`largeTableRows` の代入）、Config.LargeTableRows
- 指摘: (1) テスト用のフックが公開の `Options` に入る。(2) `largeTableRows` が使われない副リーダーにも写される。(3) 0 が「未指定」なので、閾値 0 を指定できない。
- 却下の理由: いずれも失敗のシナリオがなく、好みの問題。(1) `internal/` の中で、B-051 の受け入れ条件が「`Options` のフィールドで渡す」と定めている。(2) `sortMemory` / `sortFile` と同じ 1 つのループで写す既存の方式で、`Tables` をどのリーダーで呼んでも同じ値になる。(3) 0 を既定の意味にするのは `SortMemory` と同じ流儀で、doc コメントに書いてある。全テーブルで警告したいときは負の値を使う（新しいテーブルの推定行数は 0 なので、閾値 0 では警告が出ない）。
- 初出: B-051
- 再出: 0

## R-183 偏りのテストの許容幅（0.7〜1.3 倍）が広く、修正前のコードで落ちる保証がない
- 対象: internal/datafile/datafile_test.go の TestWriteEvenRowsPerInsertIsNotSkewed
- 指摘: 帯が広く、データも人工的なので、混ぜ方が部分的に壊れても通りうる。修正前のコードで落ちることの保証がない。
- 却下の理由: 事実と違う。`stream.go` の `mix32(h)` を `h` に戻して実行すると、末尾が `'x'` の行は N=2〜128 の全てで文の数が期待の約 2 倍になり、末尾が `'y'` の行は全てで 1 文になって、12 通りすべてが落ちる（B-058 で確認した）。`mix32` の出力は `TestMix32KnownValues` が固定値で縛る。
- 初出: B-058
- 再出: 0

## R-184 `--version` の commit が 40 桁で、ldflags のビルド（短縮形）と形が揃わない
- 対象: cmd/mysqldance/buildinfo.go の resolveBuildInfo
- 指摘: `vcs.revision` は 40 桁の全体なのに、Taskfile と goreleaser は短縮形を渡す。7 桁に切り詰めて揃えるべき。
- 却下の理由: 失敗のシナリオがなく、見た目の好み。全体のハッシュは曖昧さがなく、`git show` にそのまま渡せる。短縮の桁数は git の設定で変わるので、固定の桁に切ると衝突しうる。README に「VCS の revision」と書いてある。
- 初出: B-061
- 再出: 0

## R-185 build info 由来の version（`+dirty` の疑似バージョン）と commit の `-dirty` が二重に出る
- 対象: cmd/mysqldance/buildinfo.go の resolveBuildInfo
- 指摘: 変更のある checkout を `go build` すると、`Main.Version` が `...+dirty` の疑似バージョンになり、commit にも `-dirty` が付いて、二重に表示される。
- 却下の理由: 表示が冗長なだけで、誤りや欠落はない。version と commit は別の情報源（モジュールの版と VCS の状態）で、それぞれ Go が記録した値をそのまま出す方針（受け入れ条件はコミットの表示のみ）。どちらかを消すと、ldflags の片方だけ渡したときに `-dirty` の情報が落ちる。
- 初出: B-061
- 再出: 0

## R-186 `--version` の配線（`run` → `buildVersion`）を既定値で通すテストが無い
- 対象: cmd/mysqldance/main_test.go の TestRunVersion
- 指摘: `TestRunVersion` は ldflags 相当の値を固定するので、`run` が生の変数を出す退行を検出できない。
- 却下の理由: 既定値のとき出力はテストバイナリの build info に依存し、決定的に検証できない（`go test` のバイナリは VCS 情報を持たない）。判断のロジックは `resolveBuildInfo` の表で網羅済みで、`buildVersion` は `debug.ReadBuildInfo` を渡すだけの 2 行。
- 初出: B-061
- 再出: 0

## R-188 `writeSQLiteViews` が `sc.Views[byName[n]]` を存在確認なしで引く
- 対象: internal/writer/sqliteview.go の writeSQLiteViews
- 指摘: `OrderViews` が入力にない名前を返すと、添字 0 のビューを黙って変換する。大文字小文字だけが違う名前でも `byName` と SQLite の名前空間が食い違う。
- 却下の理由: 失敗のシナリオがない推測。`schemafile.OrderViews` は入力の名前だけを返す（MySQL のライタも同じ引き方をしている）。ビューの名前は MySQL の同じ DB 内で一意で、大文字小文字だけが違う名前は `dump` がファイル名の衝突として先にエラーにする（R-053）。
- 初出: B-062
- 再出: 0

## R-187 ldflags に `dev` / `unknown` をそのまま渡すと、未指定と区別できない
- 対象: cmd/mysqldance/buildinfo.go の resolveBuildInfo、Taskfile.yml の build
- 指摘: 既定値と同じ文字列を比べて未指定と判断するので、`-X main.version=dev` の明示指定が build info に置き換わりうる。
- 却下の理由: Taskfile の代替値 `dev` / `unknown` は「情報が無い」ことを表す既定値そのもので、build info があればそちらを出すのが B-061 の意図。意味のある値を渡す goreleaser のビルドには影響しない。空文字を未指定にする案は、`-X main.version=` の誤指定を拾うだけで利点がない。
- 初出: B-061
- 再出: 0

## R-293 SQLite の外部キーの親の判定が、テーブル名の大文字小文字を区別して引く
- 対象: internal/writer/sqlite.go の writeSQLiteTable（`defs[fk.RefTable]`）
- 指摘: `lower_case_table_names` が 1 / 2 のサーバーで `REFERENCED_TABLE_NAME` と `TABLE_NAME` の綴りが違うと、親が見つからず判定を飛ばして外部キーを出力する。
- 却下の理由: 失敗のシナリオを示せない（綴りが食い違う実例がない）。PostgreSQL のライタ（`byName[fk.RefTable]`）も同じ完全一致で引き、ライタに届くテーブル名は `dump` が大文字小文字の衝突を先に検査している（R-053）。綴りの違いに備えるなら、外部キーの出力全体（`REFERENCES` の綴りも）で揃える別件で、今回の範囲ではない。
- 初出: B-063
- 再出: 0

## R-189 SQLite の外部キーの親の判定が、接頭辞・DESC・照合順序を見ていない
- 対象: internal/writer/sqlite.go の isSQLiteParentKey
- 指摘: 接頭辞だけの UNIQUE 索引や DESC の索引を親のキーとして数える。照合順序が違うと `foreign key mismatch` になりうる。
- 却下の理由: 失敗のシナリオを示せない。InnoDB は接頭辞の索引を外部キーの参照先にできない。降順の UNIQUE 索引でも SQLite は外部キーを受け付ける（実機で `PRAGMA foreign_keys=ON` のまま子の行を挿入できることを確かめた）。この出力は列にも索引にも照合順序を付けないので、親の列と索引の照合順序は常に同じ（BINARY）。
- 初出: B-063
- 再出: 0

## R-190 `isSQLiteParentKey` が「SQLite に出力される索引」の条件を二重に持つ
- 対象: internal/writer/sqlite.go の isSQLiteParentKey と writeSQLiteTable の索引の処理
- 指摘: FULLTEXT / SPATIAL / 式 / 生成列の判定が 2 か所にあり、片方だけ変わると食い違う。FK ごとに `generated` を作り直す。
- 却下の理由: 好みの問題で、失敗のシナリオはない。`writeSQLiteTable` の判定は警告の文面と出力を分けるための分岐で、共通化すると引数が増える。食い違えば `TestSQLiteForeignKeyParentKey`（式の索引、部分一致）が失敗する。作り直しは FK の数だけで、無視できる。
- 初出: B-063
- 再出: 0

## R-191 SQLite で外部キーを落とすのでなく、警告つきで出力すべき
- 対象: internal/writer/sqlite.go の writeSQLiteTable（FK の親の判定）
- 指摘: 落とすと参照の情報と `ON DELETE` / `ON UPDATE` が失われる。出力して警告だけにするほうが穏当。
- 却下の理由: B-063 の確定した仕様（出力するか落とすかは実装時に決める）で「落として理由つきの警告」と決めた。出力すると、外部キーを有効にした利用者の子テーブルへの書き込みが `foreign key mismatch` で失敗し、これが項目の発端。落とした外部キーは警告に名前と親テーブルを書くので、黙って落とさない不変条件も満たす。
- 初出: B-063
- 再出: 0

## R-192 PostgreSQL 向けのビューの警告の注記に「NULL last」とあるのに、ORDER BY の注意が出ない
- 対象: internal/writer/sqliteview.go の keyword（`order`）と、internal/writer/postgresview.go の pgDialect.note
- 指摘: `ORDER BY` だけのビューでは注意の警告が出ず、`NULL` の並びの違いが黙って残る。
- 却下の理由: 事実に反する。`keyword` は `order by` を見ると `caution["ORDER BY"]` を立てるので、`ORDER BY` のビューは必ず注意の警告を出し、注記に `NULL` の並びも書く（`TestPostgresViews` の `view `v_a` is output, but its result may differ from MySQL: ORDER BY`）。
- 初出: B-064
- 再出: 0

## R-193 PostgreSQL 向けの `CONCAT()` の `CAST(... AS text)` が、値の文字列の形を変えうる
- 対象: internal/writer/sqliteview.go の args（`group` が真のとき）
- 指摘: DOUBLE や TIMESTAMP を `CAST` すると、MySQL と違う文字列になりうるのに、注意の警告がない。
- 却下の理由: 失敗のシナリオを示せない（「違いうる」という推測）。`||` は文字列でない引数を取れないので、`CAST` を外すと整数同士の `CONCAT` が `CREATE VIEW` で拒否され、リストア全体が止まる。止まるほうが重い。`CONCAT()` を使うビューは文字列のリテラルを含むことが多く、その場合は「a string literal」の注意の警告が出る。型を使った注意は B-113（SQLite 向け）と同じ方針で扱う。
- 初出: B-064
- 再出: 0

## R-194 `aggregateFuncs` と `pgViewFuncs` の集約関数の名前が重複し、`convertPostgresView` / `convertSQLiteView` がテスト専用
- 対象: internal/writer/postgresview.go の aggregateFuncs、convertPostgresView
- 指摘: 集約関数の名前を 2 か所に持つ。ラッパーがテストからしか呼ばれない。
- 却下の理由: 好みの問題で、失敗のシナリオはない。`pgViewFuncs` は「PostgreSQL に渡してよい関数」、`aggregateFuncs` は「GROUP BY の検査で集約とみなす関数」で、集合の意味が違う。ラッパーは B-062 から `convertSQLiteView` があり、ライタの経路（`convertView`）と同じ関数を通る。
- 初出: B-064
- 再出: 1

## R-195 PostgreSQL 向けのビューの検査が、列名だけの判定・テキストの連結で、過剰に拒否する・取り違えうる
- 対象: internal/writer/postgresview.go の pgViewEnv.BoolCols / NotOut、joinToks
- 指摘: boolean 列と生成列を列名だけで判定するので、別のテーブルの同名の整数列を使うビューまで拒否する。`joinToks` はトークンの文字列を区切りなしに連結して比べるので、別のトークン列が同じ文字列になりうる。
- 却下の理由: 前者は確定した仕様どおり（拒否する側に倒す。出力して PostgreSQL が拒否するとリストア全体が止まる）。拒否されたビューは理由つきの警告になり、黙って落とさない。正確にするには列を解決する（別名と FROM の解決）必要があり、B-115 で扱う。後者は、MySQL の `SHOW CREATE VIEW` の出力のトークンは区切りが一意で、`GROUP BY` と `SELECT` の同じ式は同じトークン列になる。連結が衝突する二つの式が同じビューの `SELECT` と `GROUP BY` に並ぶ失敗のシナリオを示せない。
- 初出: B-064
- 再出: 0

## R-196 `Writer` を包む型が、型アサーションで調べる任意のインターフェース（`ViewWriter` など）を隠す
- 対象: internal/writer/writer.go の ViewWriter / internal/dump/dump.go の extraFiles（型アサーション）
- 指摘: `Writer` を埋め込むラッパーは `WriteViews` を公開しないので、`extraFiles` がビューのファイルを作らず、ビューが黙って落ちる。
- 却下の理由: `RoutineWriter`・`TriggerWriter`・`EventWriter` と同じ既存の設計（任意のインターフェースを型アサーションで調べる。B-116 の確定した前提）。`Writer` を包む型は本番のコードに無い。あるのは `internal/dump/dump_test.go` の `recordingWriter` だけで、これは `WriteSchema` と `NewRowWriter` を記録するためのテスト用。ライタが `ViewWriter` を持たないときにビューを警告なしで落とす経路は、`--target sqlite` / `postgres` のようにスキーマファイルへ出すライタに限られ、その出力は変えていない。
- 初出: B-116
- 再出: 0

## R-197 DB 間の外部キーを置く制約ファイルを、バイト順で決めるが、復元の順序はロケールで変わりうる
- 対象: internal/writer/postgres.go の WriteConstraints（`ConstraintsFile` の比較）/ README.md の PostgreSQL の節
- 指摘: 公式イメージのエントリポイントの glob はロケールの照合順で並べるので、`a-b` と `a` のように句読点が違う DB 名では、バイト順で「後ろ」の制約ファイルが先に動いて復元が失敗する。
- 却下の理由: B-065 の確定した仕様が、順序を `LC_ALL=C` のバイト順と決めている（README の他の節、SQLite の復元例の `LC_ALL=C cat` と同じ前提）。ロケール依存の順序はダンプ側から知れず、決定性（出力が環境で変わらない）に反する。前提は README の PostgreSQL の節に書いた。
- 初出: B-065
- 再出: 0

## R-198 トリガーの見出しを読めないとき（`IF NOT EXISTS` / `OR REPLACE` など）に、修飾が無くてもダンプ全体が失敗する
- 対象: internal/schemafile/triggers.go の StripTriggerDB / internal/writer/mysql.go の WriteTriggers
- 指摘: 修飾の無いトリガーも文法に合わないとエラーになり、以前は通ったダンプが止まる。修飾があるときだけ読めばよい。
- 却下の理由: B-152 の確定した仕様が「見出しを解析できないとき（`IF NOT EXISTS` / `OR REPLACE` が付いているなど）は、黙って通さずエラーにする」と決めている（不変条件「黙って落とさない」）。修飾の有無は、見出しを読まないと分からない。`SHOW CREATE TRIGGER` が `IF NOT EXISTS` / `OR REPLACE` つきの文を返す実例は、B-151 の確認（10.11 / 11.4 / 5.7）には無い。出たら、文法を広げる項目として積む。
- 初出: B-152
- 再出: 0

## R-199 修飾の DB 名を、`lower_case_table_names` に関わらず大文字小文字を区別せずに比べる
- 対象: internal/schemafile/triggers.go の StripTriggerDB（`strings.EqualFold`）
- 指摘: 大文字小文字を区別するサーバーで、`App` をダンプ中に `app` の修飾を受け入れて取り除く。
- 却下の理由: サーバーは、表のある DB 以外にトリガーを作らせない（`Trigger in wrong schema`）ので、返る修飾は常にダンプ中の DB と同じ綴りか、`lower_case_table_names` で折りたたまれた綴り。区別して比べると、後者を誤ってエラーにする。比べるのは「ダンプ中の DB のものか」の確認だけで、取り除いて意味は変わらない（B-152 の確定した仕様）。
- 初出: B-152
- 再出: 0

## R-200 MariaDB のときだけ、テストの待たせる文・準備の本文・`STATE` の条件を MySQL と変えるのは、テストの趣旨を弱める
- 対象: internal/source/lock_test.go の TestLockTimeout / internal/source/parallel_snapshot_test.go の TestParallelSnapshotLockWaitsForRunningStatement と TestParallelSnapshotAlignedByGlobalLock / internal/source/routines_test.go の TestRoutinesKeepSQLMode
- 指摘: MariaDB で `SELECT` を `UPDATE` に変えると別の場面を試す。`Waiting for backup lock` を全サーバーで受けると緩くなる。本体を `'x'` にすると ANSI_QUOTES の経路を通らない。
- 却下の理由: B-153 の確定した仕様と設計書 11 節の B-151 (3)〜(6) が、実機（10.11 / 11.4）で確かめて決めた直し方である。MariaDB は実行中の `SELECT` を待たず、書き込みの文は待つ。`STATE` は MariaDB が `Waiting for backup lock` を返す。`"x"` は MariaDB が作成時に拒否する。MySQL では今の確認を変えていない（分岐は `isMariaDB` のときだけ）。`STATE` の条件を接続 ID で絞るのは、既存の確認の範囲を超える好みの変更。
- 初出: B-153
- 再出: 0

## R-201 削除のログに理由が無い／一時ファイルの削除が `Debug` だけ
- 対象: internal/dump/dump.go の removeStale / sweepTemps
- 指摘: `removed a file of an earlier dump` は、テーブルの削除・権限の変化・`--exclude-table` を区別できない。`sweepTemps` の削除が既定の水準では見えない。
- 却下の理由: B-089 の確定した仕様が、`removeStale` は `Info`（`file` と `database`）、`sweepTemps` は `Debug`（`file`）と決めている。古いファイルの削除は `removeStale` が所有名で決めるだけで、理由を持たない（README の「Re-dumping and removing stale files」）。理由の付与は仕様の範囲外。
- 初出: B-089
- 再出: 0

## R-202 警告の `Table` と本文のテーブル名が別々に渡される／ソートと Compact が本文に依存する
- 対象: internal/writer/writer.go の warnList.add / internal/writer/sqlite.go の writeSQLiteTable と internal/writer/postgres.go の writePostgresTable（`warn` の包み）/ internal/source/exclude.go の ExcludedRefs（ソートと Compact）
- 指摘: `Table` と本文の `table %s:` が食い違っても検出できない。同じ本文で `Table` だけが違う警告は、Compact で畳まれず、順序が本文の文面で決まる。
- 却下の理由: テーブルに紐づく警告は、全て 1 か所（`warn` の包み、`Tables`、`excludedForeignKeys`、`WriteConstraints`）で `Table` と本文を同じ変数から作る。`Tables` の警告は、テストの補助関数 `warningsOf`（internal/source/itest_test.go）が、`Table` が本文のテーブル名と一致することを毎回確かめている。`ExcludedRefs` の本文はテーブル名を含むので、同じ本文で `Table` だけが違う警告は出ない。ソートは本文、次に `Table` の順で全順序にしてあり、決定性は保たれる。B-090 の確定した仕様は「メッセージ本文は変えない」。
- 初出: B-090
- 再出: 0

## R-203 `isNegativeZero` が、`ParseFloat` で 0 に潰れる非ゼロのテキスト（`-1e-400`）を `-0` と判定する
- 対象: internal/sqlvalue/float.go の isNegativeZero（MySQL 向けの `-0e0` と PostgreSQL 向けの `'-0'` が使う）
- 指摘: `strconv.ParseFloat` はアンダーフローの入力（`-1e-400`）を、エラーなしで 0 にする。`-` で始まって 0 に読めるテキストは、全て `-0` として書かれ、非ゼロの値が黙って `-0` になりうる。
- 却下の理由: `FLOAT` / `DOUBLE` のテキストは、サーバーが実在する `double`（`FLOAT` は `col * 1e0` の正確な `double`）を印字したもので、`double` の最小のサブノーマル数（`5e-324`）より小さい値は印字されない。`ParseFloat` が 0 に潰す綴りは来ない（失敗のシナリオを示せない）。`TestFloatDoubleRoundTrip` と `TestPostgresFloatDoubleRoundTrip` が、サブノーマル数（`1e-310`、`5e-324`）を含めてビット単位で一致することを確かめている。
- 初出: B-092
- 再出: 0


## R-204 gitleaks の `regexTarget = "line"` を値の全体に当てると、複数行のセルで別の行の許可が効いてしまう
- 対象: internal/scan/scan.go の `allowlist.allowed`（`regexTarget` の `line`）
- 指摘: 「行」を値の全体として扱うので、複数行のセルでは、別の行に当たった許可の正規表現が、本物の秘密の検出を消しうる。
- 見直し（B-206）: 判断を変え、受け入れた。「行」は、一致の開始位置を含む行から終了位置を含む行まで（`\n` 区切り）で、`regex` を持たないルールだけが値の全体。設計書 20.2 の新しい意味を参照。下の「却下の理由」は B-176 当時のもので、今は当てはまらない。
- 却下の理由: B-176 の確定した仕様（「`regexTarget` の `line` は、値全体（セルの文字列）を指すものとして扱う」）そのもの。DB のセルには gitleaks の「行」に当たる単位がない。設計書 20.2 に明記してある。行ごとの分割が要るなら、別の項目として仕様から決める。
- 初出: B-176
- 再出: 0

## R-205 `--mask-rules` があるとき、環境変数 `MYSQLDANCE_SALT` が不正だと、salt を使わない変換でも実行が失敗する
- 対象: cmd/mysqldance/main.go の `--mask-rules` / `--salt-file` の読み込み（`mask.LoadSalt`）
- 指摘: `fixed` と `nullify` は salt を使わないのに、環境に 16 バイト未満の `MYSQLDANCE_SALT` があるとエラーになる。使う変換があるときだけ検証するべき。
- 却下の理由: B-166 の確定した仕様（「`--salt-file` や `MYSQLDANCE_SALT` が渡されたときは、使う変換が無くても検証する」）そのもの。後で salt を使う変換を足したときに初めて壊れる、という発見の遅れを防ぐため。`--mask-rules` が無いときは環境変数を無視する（`TestParseArgsSaltIsAlwaysChecked`）。
- 初出: B-166
- 再出: 0

## R-206 マスクの外部キー親側の検査が、除外した表と、ダンプしない DB の表からの参照を見ない
- 対象: internal/mask/validate.go の `referencedBy`
- 指摘: `--exclude-table` で除外した子表や、ダンプしない DB の子表がある親の列にも、変換が使える。別々に復元すると子が孤児になる。
- 却下の理由: B-166 の確定した仕様の範囲外。ダンプに出ない表は、この出力の中に孤児を作らない。ダンプしない DB の参照は、README の「Masking rows」に「見ない」と明記している。見るには他のスキーマの `KEY_COLUMN_USAGE` を読む必要があり、別の項目として仕様から決める（B-170 が外部キーの追従を扱う）。
- 初出: B-166
- 再出: 0

## R-207 列名の長い語は部分一致なので、`address_id` や `email_verified` のような列も検出になる
- 対象: internal/scan/builtin/pii-columns.toml の `pii-column-*` の `path`（部分一致の語）
- 指摘: 長い語が列名のどこにでも一致するので、外部キーやフラグの列が誤検出になる。語の後ろに接尾辞の条件を付けるか、`_id` などを除くべき。
- 却下の理由: B-181 の確定した仕様（長くて紛れにくい語は列名の中の部分一致）。列名からの推定は目安で、見逃しより誤検出を取る向き（設計書 20.6）。先読みの無い RE2 では、`_id` などの除外を 1 つの `path` に書くと、語の位置ごとの組み合わせで読みにくくなる。誤検出は `pii-columns.toml` の冒頭に書いてあり、`disabledRules` か利用者のルールで直せる。
- 初出: B-181
- 再出: 0

## R-208 `pii-column-name-generic` を外すと `customers.name` も見逃す。表で絞るべき
- 対象: internal/scan/builtin/pii-columns.toml の `pii-column-name-generic`
- 指摘: 列名がちょうど `name` のルールは、外すと氏名の `name` 列も失う。非人物の表を除く `path` にするか README に書くべき。
- 却下の理由: B-181 の確定した仕様（`products.name` の誤検出が多いので、別のルールにして外しやすくする）。表名の一覧は環境ごとに違い、同梱の既定にできない。利用者のルールで同じ `id` を上書きすれば、表で絞れる（テスト `TestPIIColumnsWithOptions`）。`scan` のフラグと一緒に README へ書くのは B-177。
- 初出: B-181
- 再出: 0

## R-209 scan-k がダンプ用の検証（`Resolve`）をそのまま走らせ、測定に関係ない規則の誤りでも終了コード 2 になる
- 対象: internal/mask/quasi.go の QuasiTables
- 指摘: 印を付けた列の測定に要るのは構造の検査だけで、変換の鍵の検査（`checkKeys`）や空の salt での組み立ては要らない。構造だけに絞るべき。
- 却下の理由: B-196 の確定した仕様が「検証（存在しない列、生成列、重複、ビュー）は B-165 の `Rules.Validate` をそのまま使う」と決めている。同じファイルをダンプにも使うので、ダンプで通らない規則を測定だけ通すと、測った結果が実際の運用と食い違う。空の salt は行を変換しないので鍵は使われない（`QuasiTables` のコメント）。
- 初出: B-196
- 再出: 0

## R-210 最初の引数が `scan-k` のとき、その名前の DB のダンプが別の動作になる（互換性の破れ）
- 対象: cmd/mysqldance/main.go の run（サブコマンドの振り分け）
- 指摘: `mysqldance scan-k`（フラグなし）は以前その名前の DB をダンプした。明示の印を要求するか、破壊的変更として扱うべき。
- 却下の理由: B-196 の確定した仕様（`os.Args[1]` がサブコマンド名と完全に一致するときだけサブコマンド。DB 名が同じならフラグを先に書く）。README の Usage に回避策を書いた。ダンプには `-o` が必須で、`-o` を先に書く通常の呼び出しは変わらない（テスト `TestScanKIsASubcommandOnlyAsTheFirstArgument`）。
- 初出: B-196
- 再出: 0

## R-211 バーの最後の 1 コマが、commit と古いファイルの削除の間、固まって見える
- 対象: internal/dump/dump.go の Run（`opt.prog.stop()` の位置）、internal/dump/progress.go の stop
- 指摘: バーを止めて消すのが `st.commit()` と `removeStale` の後なので、その間は最後の割合が止まったまま残り、停止したように見える。最後の表を読み終えた直後に止めるべき。
- 却下の理由: B-203 の確定した仕様は、バーを止めて消すのを「ダンプの終了時（`dump finished`、エラーの記録の前）」と決めていて、記録の `dump progress` と同じ位置（`dump finished` の直前）で止める。ファイルを置き換える段階の時間はバーの範囲外で、割合は 99 で止まる（`percent` の規則）。早く止める変更は、`dump progress` の記録の終わり方（README の Progress 節）も変えるため、別項目で扱う。
- 初出: B-203
- 再出: 0

## R-212 `auto` は端末だとバーを選び、`--progress-interval` を明示しても記録が出なくなる
- 対象: cmd/mysqldance/main.go の parseArgsTo（`--progress` の解決）
- 指摘: 端末（pty を使う CI など）で `--progress-interval 30s` を指定しても、バーが選ばれて記録が出ず、ログが `\r` だらけになる。明示した間隔があれば記録を続けるか、組み合わせを拒否すべき。
- 却下の理由: B-203 の確定した仕様が、「`--progress-interval` は `log` の間隔だけを決める」「端末で `auto` にすると、バーが出て記録は出なくなる（今までと変わる点。README に書く）」と決めている。記録が要る場合は `--progress log` を指定する。README の `--progress` の説明と Progress 節に書いた。
- 初出: B-203
- 再出: 0

## R-213 `regexTarget = "line"` の行が末尾の `\r` を含むので、`EXAMPLE$` が CRLF のセルに当たらない
- 対象: internal/scan/scan.go の `matchLines`
- 指摘: 行を `\n` だけで区切り `\r` を残すと、`$` で終わる許可の正規表現が CRLF のセルで効かず、許可したはずの検出が出る。`\r` を 1 つ取り除くか、README に書くべき。
- 却下の理由: B-206 の確定した仕様（ユーザーが選択）が、「`\n` で区切る。`\r` は取り除かない」と決めている（gitleaks の「行」と同じ意味）。効かない向きは検出が増える側で、見逃しにならない。CRLF のデータでは `\r?$` と書く。
- 初出: B-206
- 再出: 0

## R-214 `regex` を持たない（`path` だけの）ルールで、`line` の許可が値の全体に当たる
- 対象: internal/scan/scan.go の `Config.Scan`（`r.regex == nil` の分岐）
- 指摘: 複数行のセルで、別の行に当たった許可が、`path` だけのルールの検出を値の全体で消す。R-204 と同じ問題が残る。
- 却下の理由: B-206 の確定した仕様が、「`regex` を持たないルールでは、値の全体のまま」と決めている。一致の位置が無いので、「一致を含む行」が定まらない。
- 初出: B-206
- 再出: 0

## R-215 `paths` を捨てる取り込みの方針が、`OR` の許可リストで許可を広げる
- 対象: docs/superpowers/specs/2026-11-09-mysqldance-design.md の 20.2（B-206 の `paths` の方針）
- 指摘: `paths = ['\.pdf$'], regexes = ['^test']` の `OR` の許可リストで `paths` を捨てると、`^test` が全ての列で許可するので、許可が広がる。
- 却下の理由: `OR` では、`regexes` は `paths` と無関係に、元から全ての列で許可している。`paths` を捨てると、列名への許可が消えるだけで、許可は増えない。`AND` のときだけ、`paths` を捨てると許可が広がるので、許可リストごと捨てると決めた。
- 初出: B-206
- 再出: 0

## R-216 接続タイムアウトで切れたエラーに、読み取りタイムアウトのヒントも重なる
- 対象: internal/source/connect.go の connectTimeoutError と withReadTimeoutHint
- 指摘: 接続タイムアウトのエラーはドライバの `ErrInvalidConn` を包みうるので、`--read-timeout` があると「読み取りタイムアウトかもしれない」が重なり、別のフラグを指す。
- 却下の理由: 再現しない。`--read-timeout 1m --connect-timeout 300ms` で応答しないサーバーに接続すると、エラーは接続タイムアウトだけを挙げ、読み取りタイムアウトは挙げない（TestOpenConnectTimeoutDoesNotBlameReadTimeout）。期限で切れた接続のエラーは `ErrInvalidConn` ではない。
- 初出: B-109
- 再出: 0

## R-217 権限の DB 名を、`lower_case_table_names` に応じて大文字小文字を区別せずに比べる
- 対象: internal/source/grants.go の matchDBPattern、covers
- 指摘: `lower_case_table_names` が 1 / 2 のサーバーでは、権限の DB 名は大文字小文字を区別しないので、`GRANT TRIGGER ON `MyDB`.*` のアカウントが `mydb` のダンプで誤ってエラーになる。
- 却下の理由: 区別しない比べ方に変えると、`lower_case_table_names=0`（大文字小文字を区別するサーバー）で `MyDB` への権限を `mydb` の権限と見なし、権限がないのに検査を通す。通すと、見えないトリガー・ルーチン・イベントが黙って落ちる。B-110 は、誤ってエラーにするより黙って落とす方を避ける（不変条件「黙って落とさない」）。`lower_case_table_names` が 1 のサーバーは、権限の DB 名も小文字で保存するので、`SHOW GRANTS` の綴りとダンプ中の DB の綴りは、小文字に折りたたまれた同じものになる。2（macOS）の環境で綴りが違う権限は、エラーの文言どおり DB 単位で付け直せる。設計書 11 節の B-110 に、権限を数える範囲を書いた。
- 初出: B-110
- 再出: 0

## R-218 表・ルーチン単位の権限だけのアカウントを誤ってエラーにする
- 対象: internal/source/grants.go の parseScope、covers、requirePrivilege
- 指摘: `GRANT TRIGGER ON db.t` を全表に付けたアカウントや、`GRANT EXECUTE ON PROCEDURE db.p` を全ルーチンに付けたアカウントは、サーバーが全部を列挙するのに、検査でエラーになる。コメントの「足りないと確かめられたときだけ言う」と食い違う。
- 却下の理由: B-110 の確定した仕様が、列挙されない物を黙って落とさずエラーにすると決めている。表単位の権限は、あとで作られた表のトリガーや、権限のない表のトリガーを見せないので、「全部を見られる」と言えない。見えない物の有無は分からない（実機で、権限がないことと無いことは区別できない。設計書 11 節）ので、「全部見える」と確かめられない限りエラーにする。コメントの「確かめられたとき」は、`SHOW GRANTS` を読めない、形が分からない、ロールがあるときに飛ばす範囲の話で、読めた権限が足りないときは、足りないと確かめられている。DB 単位で付け直せばよく、README の「Privileges for listing objects」と設計書 11 節に書いてある。
- 初出: B-110
- 再出: 0

## R-220 `--definer=keep` を `--target sqlite` / `postgres` と組み合わせても、警告もエラーも出ない
- 対象: cmd/mysqldance/main.go の `--definer` の扱い
- 指摘: 効かない組み合わせを黙って受け入れるのは、「黙って落とさない」に反する。警告か使い方のエラーにすべき。
- 却下の理由: B-111 の確定した仕様が「`--definer` は `--target sqlite` / `postgres` では何もしない（エラーにしない）」と決めている。出力に `DEFINER` を残す対象が無いので、落とすものも無く、黙って落とす情報は無い。`TestParseArgsDefiner` が確かめている。README に書いた。
- 初出: B-111
- 再出: 2（B-112 の 2 回目のレビューでも同じ指摘。コメントを足した）（B-112: `--sql-security=invoker` でも同じ指摘。ルーチンは出さず、ビューは `SQL SECURITY` を落とすので、書き換える対象が無い。B-112 の確定した仕様が「何もしない（エラーにしない）」と決めている。`TestParseArgsSQLSecurity` が確かめ、`main.go` にコメントを足した）

## R-222 `RoutineSecurityInvoker` が `NO_BACKSLASH_ESCAPES` のルーチンのシグネチャ行の終わりを誤る
- 対象: internal/schemafile/sqlsecurity.go の signatureEnd（`skipQuoted` の再利用）
- 指摘: `skipQuoted` は `'` と `"` の中の `\` をエスケープとして読む。`NO_BACKSLASH_ESCAPES` で作ったルーチンの、`\` で終わる文字列（ENUM の値など）の引用の終わりを誤る。
- 却下の理由: 誤ると、閉じない引用になって `-1`（エラー）か、本体の中の改行になる。後者は `SQL SECURITY` が本体に入って復元が構文エラーになるだけで、黙って DEFINER のままにはならない。B-112 の確定した仕様の範囲（シグネチャの型の中の改行）の外で、`\` で終わる文字列をシグネチャ行に持つ `NO_BACKSLASH_ESCAPES` のルーチンは現実には稀。
- 初出: B-112
- 再出: 0

## R-223 `RoutineSecurityInvoker` と `ViewSecurityInvoker` の読み取りが、SHOW CREATE の決まった形に頼っている
- 対象: internal/schemafile/sqlsecurity.go の RoutineSecurityInvoker、viewSecurity
- 指摘: 本体が字下げで始まる場合、特性の行が 1 行に 2 つある場合、MariaDB の ORACLE モードや余分なトークンがある見出しで、誤って書き換える、または 2 つ目の `SQL SECURITY` を足す。
- 却下の理由: B-112 の確定した仕様が、実機（MySQL 8.4 / 5.7.44、MariaDB 10.11）の `SHOW CREATE` の形（特性は 1 行に 1 つ、4 つの空白の字下げ。本体は字下げの無い行から始まる。`SQL SECURITY` は本体の文の先頭になれない）を前提にしている。形が違う見出しは `ViewSecurityInvoker` がエラーにし、黙って DEFINER のままにはならない（`TestViewSecurityInvokerUnparsable`）。ルーチンで形が違っても、二重の `SQL SECURITY` は復元の構文エラーになるだけで、権限が黙って残ることはない。
- 初出: B-112
- 再出: 0

## R-221 `StripTriggerDB` が `DEFINER` を常に読み飛ばし、二重引用符の `DEFINER` を読めない
- 対象: internal/schemafile/triggers.go の skipDefiner
- 指摘: `strip` のときも `DEFINER` を許すので検査が緩む。`ANSI_QUOTES` では `"u"@"h"` が出て、`--definer=keep` で見出しを読めずに失敗する。
- 却下の理由: 取得の接続は `SET SESSION sql_mode = ''` と `sql_quote_show_create = 1` に固定されている（`internal/source/dialect.go`）。`SHOW CREATE` は常にバッククォートで引用し、`R-090` も同じ。`strip` では `DEFINER` は先に除かれているので、読み飛ばす分岐は通らない。読めない見出しは「黙って渡さない」ためエラーになる（`TestMySQLTriggersUnreadableHeadingIsAnError`）。
- 初出: B-111
- 再出: 0

## R-219 MySQL 8.x の `SHOW GRANTS` はロールの行を出さないので、ロール経由の権限を持つアカウントを誤ってエラーにする
- 対象: internal/source/grants.go の parseGrants、readGrants
- 指摘: `mandatory_roles` や `activate_all_roles_on_login` で有効になるロールは `GRANT role TO user` の行として出ないので、直接の権限だけを見て、権限があるのにエラーにする。
- 却下の理由: 再現しない。MySQL 8.4 の実機で、`mandatory_roles` のロール（`GRANT TRIGGER ON *.*`）を、`activate_all_roles_on_login` が OFF のときも ON のときも、`SHOW GRANTS` は `GRANT mr TO mu` の行を出した（ON のときは `GRANT TRIGGER ON *.*` を畳み込んだ上で、その行も出す）。ロールの行があると `parseGrants` は「不明」にして検査を飛ばす（`TestPrivilegesThroughARole`、設計書 11 節の B-110）。
- 初出: B-110
- 再出: 0

## R-224 大文字小文字を区別しない文字列の列の警告が、相手の列の照合順序（`_bin` など）を見ない
- 対象: internal/writer/sqliteviewtypes.go の typeCautions（`other`）
- 指摘: `_ci` の列と `_bin` の列の比較は、MySQL でも大文字小文字を区別するので、警告は偽陽性になる。
- 却下の理由: B-113 の確定した仕様が「別の解決できた文字列の列と比較演算子で比べられている」を条件にしており、相手の照合順序は条件にない。警告が 1 件増えるだけで、出力は変わらない。`_ci` と `_bin` の列を比べる構成は稀で、どちらの照合順序が勝つかはサーバーの規則に依る（照合順序の強制度の規則を実装しない）。`TestSQLiteViewTypeCautions` の「case-insensitive column against a binary one」がこの挙動を固定している。
- 初出: B-113
- 再出: 0

## R-225 同じ別名が 2 つの表に使われると、ビュー全体でその別名の列の型の警告が出なくなる
- 対象: internal/writer/sqliteviewtypes.go の resolveViewColumns（`ambiguous`）
- 指摘: 別々の副問い合わせが同じ別名を別の表に使うと、どちらの列も解決されず、型の警告が黙って落ちる。スコープ（括弧の深さ、SELECT）を追えば解決できる。
- 却下の理由: B-113 の確定した仕様が「引けない列は『型が分からない』ものとして扱い、新しい警告の理由にしない。README に限界を書く」としている。誤った表に解決して偽の警告を出すより、解決しないほうを選んでいる。README に「an alias used for two tables are not looked at」と書いた。落ちるのは型に基づく警告だけで、構文だけの警告は変わらない。スコープの解析は、この項目の範囲を超える。
- 初出: B-113
- 再出: 0

## R-226 単項の符号と、括弧で包まれたオペランドを、型の警告が区別しない
- 対象: internal/writer/sqliteviewtypes.go の typeCautions（`viewArithOps`）
- 指摘: `-t.price` は符号で、算術ではない。`(t.price) > 5` は、オペランドが括弧に包まれているので見落とす。
- 却下の理由: B-113 の確定した仕様が「比較演算子または算術演算子の隣のオペランド」を条件にしている。`-` の隣は算術演算子の隣として警告する（SQLite は TEXT の `-'12.50'` を実数にするので、MySQL の DECIMAL と結果が変わる）。括弧のオペランドは、仕様の範囲外（README の限界）。見落としは警告が出ないだけで、出力は変わらない。
- 初出: B-113
- 再出: 0

## R-227 `argOf` が、括弧の前の語が関数の呼び出しかを確かめず、2 番目以降の引数も数える
- 対象: internal/writer/sqliteviewtypes.go の argOf
- 指摘: 関数でない語（キーワード、別名）の後ろの括弧を、その名前の関数の引数と読む。`round(1, t.price)` の 2 番目の引数も数える。
- 却下の理由: 結果は関数名の一覧（`viewNumericFuncs`、`min`、`max`）に当たったときだけ使われ、その語は予約語ではない。別名や列名は backtick の識別子で、`argOf` が見る語（`tokWord`）にならない。引数の位置は B-113 の仕様が「引数」とだけ書いており、どの位置も数える。`round(5, t.price)` のように、桁数の位置の列を警告するのは偽陽性になるが、警告が 1 件増えるだけで、出力は変わらない。
- 初出: B-113
- 再出: 1

## R-228 SQLite の外部キーの親が `defs` に無いとき、大文字小文字の違いで外部キーを落とす
- 対象: internal/writer/sqlite.go の writeSQLiteTable（`defs[fk.RefTable]`）
- 指摘: `lower_case_table_names` が 1 / 2 のサーバーで `REFERENCED_TABLE_NAME` の綴りが表名と違うと、親が見つからず、有効な外部キーを「親が出力されない」と警告して落とす。
- 却下の理由: B-114 の確定した仕様が「`defs[fk.RefTable]` の引き方（完全一致）は今のまま変えない」と決めている。綴りが食い違う実例は示されておらず、PostgreSQL のライタ（`byName[fk.RefTable]`）も同じ完全一致で引く。ライタに届く表名は `dump` が大文字小文字の衝突を先に検査している。R-293 と同じ理由。
- 初出: B-114
- 再出: 0

## R-229 SQLite の「親が出力されない」警告の文言が、外部キー自体を落とすことを言っていない
- 対象: internal/writer/sqlite.go の writeSQLiteTable（警告の文言）
- 指摘: `foreign key X references table Y, which is not output` の「is not output」は表のことで、外部キーが出力されないのかが読み取れない。
- 却下の理由: B-114 の確定した仕様が、PostgreSQL のライタに揃えた文言（`foreign key X references table Y, which is not output`）と決めている。警告の前に `table child:` が付き、他の警告と同じく、警告が出た外部キーは出力に無い。
- 初出: B-114
- 再出: 0

## R-230 `hash_keep_shape` が、ひらがな・カタカナ・漢字以外の非 ASCII の文字を、UTF-8 のバイト長だけで写す
- 対象: internal/mask/shape.go の shapeRange（2 バイトはラテン拡張 A、3 バイトは漢字、4 バイトは絵文字）
- 指摘: ギリシャ文字・キリル文字・ハングル・稀な漢字（4 バイト）などが別の種類の文字になり、文字種が保たれない。
- 却下の理由: B-167 の確定した仕様（ユーザーが選択）が、「上のクラスのどれでもない文字は UTF-8 のバイト長が同じ別の文字に写す」と決めている。保つと約束するのはバイト長と文字数で、文字種は数字・英大小・ひらがな・カタカナ・漢字・絵文字だけ。README にも書いてある。クラスを増やす案は、必要になったら別の項目にする。
- 初出: B-167
- 再出: 0

## R-231 UNIQUE の衝突の判定が、非 ASCII の大小の同一視と PAD SPACE の末尾の空白を見ない
- 対象: internal/source/uniquecheck.go の key / foldASCII
- 指摘: `_ci` の照合順序は、ラテン拡張 A の大小やアクセントも同一視する。`hash_keep_shape` が 2 バイトの文字をラテン拡張 A に写すので、そこで大小違いの出力が衝突しても検出されない。また PAD SPACE の照合順序では、末尾の空白だけが違う値が同一視される。
- 却下の理由: B-168 の確定した仕様（ユーザーが選択）が、「ASCII の英大小文字だけを畳んで比べる。アクセント・かな・全角半角の同一視は検出しない（復元時に初めて分かりうる。README に書く）」と決めている。広げる案は、必要になったら別の項目にする。README の限界の記述に、非 ASCII の大小と PAD SPACE を足した。
- 初出: B-168
- 再出: 0

## R-232 `foldsCase` が、照合順序が空の列を、バイトの比較に倒す
- 対象: internal/mask/unique.go の foldsCase
- 指摘: 照合順序がカタログに無い文字列の列は、バイトで比べるので衝突を見逃す。空の照合順序はエラーか大小無視にすべき。
- 却下の理由: 文字列の列の `COLLATION_NAME` は、MySQL 5.6 から 8.4 と MariaDB の `information_schema.COLUMNS` で常に値がある。空になるのは数値・日時・バイナリなど、照合順序を持たない型だけで、それらはバイトの一致が正しい比べ方。
- 初出: B-168
- 再出: 1

## R-233 UNIQUE の衝突の判定が、キーのある表では全行を書き出した後に失敗する
- 対象: internal/source/rows.go の eachRowOf（`uniq.verify`）
- 指摘: キーのある表は行を流しながらライタに渡すので、衝突は表を全部書いてから分かる。無駄な作業と、フックの副作用が先に起きる。
- 却下の理由: 衝突は全行を比べないと分からず、読み終えるまで確定しない。ライタの出力は一時ファイル（`.mysqldance-NNNN.tmp`）で、README の「Failure handling」の「コミット前の失敗」のとおり、失敗すれば最終のパスは何も変わらず一時ファイルも消える。B-168 の仕様は「表を読み終えてから整列して隣同士を比べる」と決めている。
- 初出: B-168
- 再出: 0

## R-234 JSON のパスの途中にある JSON の `null` を、型の違いのエラーにする
- 対象: internal/mask/jsonrewrite.go の value（`notContainer`）
- 指摘: オブジェクトが `null` の行はよくあり、1 行でダンプ全体が止まる。`null` は「項目がない」と同じに扱うべき。
- 却下の理由: B-169 の確定した仕様が「パスの途中の型が違う（キーを指すのに根が配列、`[*]` を指すのに配列でない値）場合は、エラー」で、`null` も型が違う値。README の「Masking rows」に、途中の `null` もエラーになると書いた（`TestPathsTypeMismatchIsAnErrorWithoutTheValue` の `key on null`）。緩めるなら、仕様を決め直す別の項目にする。
- 初出: B-169
- 再出: 0

## R-235 `fixed` の JSON の数値が、倍精度に収まらないときの検査が無い
- 対象: internal/mask/fixed.go の buildFixedLeaf（`scanNumber` による文法の検査だけをしている）
- 指摘: `1e999` のような数値が文法の検査を通り、復元で失敗する。
- 却下の理由: 規則ファイルの数値は `maxScalarText`（200 文字）までで、倍精度の上限（約 1.8e308 は 309 桁）に届かない。`1.0e999` は YAML が文字列として読むので、数値の葉には使えない。再現するテストが書けなかった（書いて確かめた）。
- 初出: B-169
- 再出: 0

## R-236 親側の検査が、列数の合わない外部キーを黙って落とす
- 対象: internal/mask/validate.go の referencingKeys（`pos < len(fk.Columns)` の絞り込み）
- 指摘: 子の列の数と親の列の数が合わない外部キーを、親側の検査が無視する。
- 却下の理由: カタログの外部キーは `internal/source/def.go` の外部キーの読み出しで、行ごとに `Columns` と `RefColumns` へ同時に足して作るので、長さは必ず等しい。合わないのはテストの手組みのカタログだけで、実サーバーでは起きない。子の側には、手組みのカタログで panic しないよう検査を置いた（B-170）。
- 初出: B-170
- 再出: 0

## R-237 `--strict-rules` が、全部の行が NULL の列のルールを「当たらない」として失敗にする
- 対象: internal/mask/plan.go の RuleUsage.Unused、internal/dump/mask.go の reportMaskUsage
- 指摘: NULL だけの列や、どの文書にも無い任意のパスは正当なデータで、書き間違いと区別できない。そのルールを持つ表で `--strict-rules` が毎回終了コード 1 になる。
- 却下の理由: B-172 の確定した仕様（「当たった行は、ルールの列の値が NULL でない行」「全部の行が NULL の列のルールが 0 件として報告される」が受け入れ条件）そのもの。存在しない列は `Resolve` でエラーになるので、0 件になるのは NULL だけの列かパスの書き間違いに限られる。区別できないことは README の「Masking rows」に書いた。ルールごとの例外は仕様に無く、必要なら別の項目にする。`fixed` と `hash_keep_shape` と `nullify` は NULL をそのまま返す（`fixed.go` の `in.Value.IsNull()`）ので、NULL の列を「変換が書き換える」ルールは今は無い。
- 初出: B-172
- 再出: 1（NULL を書き換える変換が無いか、という形で再出。`Plan.Table` の `hits` にコメントを足した）

## R-238 `--strict-rules` の失敗が、`dump finished` のあとに返る
- 対象: internal/dump/dump.go の Run（`reportMaskUsage` と `dump finished` の順）
- 指摘: ログだけで成否を判断する利用者は、`dump finished` があるので成功と見なす。失敗の記録を `dump finished` の前に出すか、件数を `dump finished` に入れるべき。
- 却下の理由: B-172 の確定した仕様が「ダンプを書き終えたあとに終了コード 1 で終える。出力は完成したまま」。`dump finished` は「ファイルが置かれ、古いファイルが消えた」ことを表し、それは本当に起きている。判定は終了コードで行い、0 件のルールは `WARN` で `dump finished` の前に出る。README の「Masking rows」にこの順を書いた。
- 初出: B-172
- 再出: 0

## R-239 scan が、型名の除外リストにない型（`VECTOR`、`UUID` など）を文字列として読む
- 対象: internal/scanrun/scanrun.go の `Scannable`、`notText`
- 指摘: 除外リストは未知の型を文字列として読むので、バイナリの列に正規表現が当たる。文字列の型の許可リストにするか、未知の型は読まずに警告するべき。
- 却下の理由: B-177 の確定した仕様が「検査する列は、`BINARY` / `VARBINARY` / `BLOB` 系 / `BIT` / 空間型でないもの」（除外の形）。MySQL 9.7.4 の `VECTOR` は B-242 で `notText` に足した。許可リストにすると、未知の文字列型の列を黙って検査から外す（見逃す側に倒れる）。README の「Scanning for sensitive values」に、読まない型を書いた。型を足す必要が出たら `notText` に足す。
- 初出: B-177
- 再出: 0

## R-240 scan が生成列を読まない（`HEX(blob)` などの導出値を見逃す）
- 対象: internal/scanrun/scanrun.go の `scanTable`（`TableInfo.Columns` だけを読む）
- 指摘: 生成列は `SELECT` で読めるので、`HEX(bin_col)` のような導出で文字列になった値や、生成列の名前に当たる列名ルールが見逃される。読むか、読まない列を警告するべき。
- 却下の理由: B-177 の確定した仕様が「検査する列は、`TableInfo.Columns`（生成列を除く、ビューを除く）」で、受け入れ条件にも「生成列を読まない」がある。ダンプも生成列を書かないので、scan は ダンプに出る列と同じ範囲を見る。見逃す場合があることは README の「Scanning for sensitive values」の「What is not scanned」に書いた（元の列が文字列なら、その列で見つかる）。生成列も読むなら別の項目にする。
- 初出: B-177
- 再出: 0

## R-241 scan が、同じ `id` の 2 つのルールを 1 つの行にまとめる
- 対象: internal/scanrun/scanrun.go の `scanTable`（`seen` と `rows` を `RuleID` で数える）
- 指摘: 同じ `id` のルールが 2 つあると、ROWS が合算され、どちらのルールが当たったか分からない。ルールの番号で数えるか、重複を拒否するべき。
- 却下の理由: B-177 の確定した仕様が、報告の単位を（列、ルール `id`）としている（「1 つの行で同じ（列、ルール）に何回当たっても 1 行と数える」）。`id` は gitleaks 互換の設定でルールを指す名前で、同じ `id` の再定義は `[extend]` で組み込みのルールを置き換える使い方（`TestExtendOwnRuleReplacesBuiltinOfTheSameID`）。報告が `id` で数えるのは意図どおりで、`Match` も `RuleID` しか持たない。
- 初出: B-177
- 再出: 0

## R-242 `hash_email` が、元のアドレスが `host` より短いと、ダンプ全体を止める
- 対象: internal/mask/email.go の buildHashEmail（`n < 1` のエラー）
- 指摘: `example.invalid`（15 バイト）が既定なので、`bob@example.com` のような短いアドレスが 1 行あるだけでダンプが止まる。短い host に退避するか、host を切り詰めて長さを保つべき。
- 却下の理由: B-185 の確定した仕様が「N が 1 未満（`host` が元のメールより長い。元が短いとき）はエラー」で、受け入れ条件にも「N が 1 未満、`@` のない値は、値を含まないエラーになる」がある。長さを保つ（`VARCHAR(n)` に収まる）ことと、host を勝手に変えないこと（本番の利用者に届かないドメインに固定する目的）を、黙って曲げないための決定。短いアドレスがある列は、短い `host`（例: `a.invalid`）を指定する。README に書いてある。
- 初出: B-185
- 再出: 0

## R-243 `hash_email` のローカル部の文字が、`mod 36` で一様でない
- 対象: internal/mask/email.go の buildHashEmail（`st.number(raw, 2)%36`）
- 指摘: 2 バイトの数を 36 で割った余りなので、アルファベットの先頭の文字がわずかに多く出る。棄却サンプリングにするべき。
- 却下の理由: 偏りは 65536 mod 36 = 16 なので、先頭の 16 文字の確率が約 0.05% 高いだけで、マスクの強さには関係しない。`hash_keep_shape` も同じ方式（`number` の 2 バイトの余り）で、キーストリームを使い回す前提（B-185 の仕様）に合わせている。棄却サンプリングは出力が値ごとに可変の長さのストリームを要し、既存の出力の決定性の議論を増やす。
- 初出: B-185
- 再出: 0

## R-244 `hash_email` のエラーに `DB.TABLE.COLUMN` が入らない
- 対象: internal/mask/email.go の buildHashEmail（`colType` だけを入れたエラー）
- 指摘: 関数が列の型しか持たないので、エラーに表と列の名前が出ない恐れがある。
- 却下の理由: `Func` のエラーは internal/mask/plan.go が `column %q (rule DB.TABLE.COLUMN): %w` で包む。実際の挙動は `TestHashEmailErrorsHoldNoValue` が、表の名前・型が入り、値が入らないことで確かめている。
- 初出: B-185
- 再出: 0

## R-245 ドライバのログの、パスワードの置換が、短いパスワードで文を壊す
- 対象: internal/source/driverlog.go の Print（`strings.ReplaceAll(msg, d.password, "***")`）
- 指摘: パスワードが `o` のように短いと、`i/o timeout` の一部まで `***` になる。ドライバが別の形（URL エスケープなど）で出したパスワードは隠れない。短いパスワードは置換しないか、置換をやめるべき。
- 却下の理由: B-117 の確定した仕様が「漏れの防止として、文に接続のパスワード（空でないとき）が含まれていたら `***` に置き換える」で、受け入れ条件にも「パスワードが空のときは置換しない」だけが例外として書いてある。ドライバには DSN を渡さないので、実際にはパスワードが文に入る経路は無く、置換は念のための保険（誤って漏らすより、まれに文が読みにくくなるほうを選ぶ）。別の形での漏れは保険の範囲外。
- 初出: B-117
- 再出: 0

## R-246 主キーの衝突の検査は、`_ci` 以外の照合順序で「等しい」値を見つけられない
- 対象: internal/mask/unique.go の buildUniques（主キーを検査に含める）、foldsCase
- 指摘: 主キーが `utf8mb4_0900_ai_ci` などのとき、アクセントや全角半角だけが違う 2 つの値は照合順序では等しいのに、検査はバイトの違いとして通す。復元で主キーの重複になる。主キーの変換を拒否するか、実際の照合順序で比べるべき。
- 却下の理由: B-168 の確定した仕様（ユーザーが選択）が、ASCII の英大小だけを畳み、他は「復元時に初めて分かりうる」として README に書くと決めている。B-171 の仕様は主キーの組を B-168 の検査（`newUniqueChecker`）に載せると決めており、検査を変えるのは範囲外。README の「Collisions on a unique index」が主キーも含むと明記している。バイトが等しい鍵は照合順序によらず衝突として検出するので、並べ替えのキーに同点は残らない。
- 初出: B-171
- 再出: 0

## R-247 `nullify` など、`BreaksKeys` でない変換を並び替えのキーに掛けても、並べ直さない
- 対象: internal/mask/validate.go の Resolve（`noteReorder` は `UniqueChecked` のときだけ）
- 指摘: 主キーの列に `UniqueChecked` でない変換が掛かると、行は元の順のまま出る。
- 却下の理由: B-171 の確定した仕様が「`nullify` の扱いは変えない」と決め、並べ直すのは `UniqueChecked` の変換（`hash_keep_shape`、`hash_email`）に限る。`fixed` は `BreaksKeys` で拒否される。登録済みの変換で主キーに掛かりうる残りは `keep`（値を変えない）と `nullify` だけで、`nullify` は `buildNullify`（internal/mask/fixed.go）が NOT NULL の列を拒否する（`!c.Column.Nullable`）。並び替えのキーの列は常に NOT NULL なので、主キーが NULL になる行は作れない。
- 初出: B-171
- 再出: 0

## R-248 並び替えのキーの整数の解析が、変換の出力が整数でないときに読み取りの途中で失敗する
- 対象: internal/source/rowcodec.go の appendOrderKey（`ParseInt` / `ParseUint`）
- 指摘: `checkSortable` は整数型の列を受け入れるが、変換が整数でない文字列を返すと、計画の時点でなく読み取りの途中で失敗する。
- 却下の理由: `UniqueChecked` の変換（`hash_keep_shape`、`hash_email`）は文字列型（`CHAR`、`VARCHAR`、`TEXT`）にしか使えない（`checkApplies`）ので、変換が掛かるのは文字列の列で、整数の列は変換されずに読んだままの値が入る。整数でない値が入るのは壊れたデータだけで、そのときは値を出さないエラーで止まる（`TestOrderKeyRefusesWhatItCannotSort`）。
- 初出: B-171
- 再出: 0

## R-249 scan が JSON の文書を `json.Unmarshal` で丸ごと木にする（不正な UTF-8 が U+FFFD になる、メモリが増える）
- 対象: internal/scanrun/scanrun.go の `colScan.cell`（`json.Unmarshal(cell, &doc)`）
- 指摘: 不正な UTF-8 を含む文字列が U+FFFD に置き換わってから検査される。行ごとに文書全体の木を作るので、大きい文書でメモリと GC の負担が増える。`json.Decoder` の `Token()` で流すべき。
- 却下の理由: 型名が `JSON` の列（MySQL 5.7 以降）は、サーバーが UTF-8（`utf8mb4`）で正しい JSON だけを保存するので、不正な UTF-8 は入らず、U+FFFD への置き換えは起きない（MariaDB の `JSON` は `LONGTEXT` で、この経路に入らない）。セルは `sql.RawBytes` として既にメモリにあり、木はその定数倍。同時に存在する木は 1 行ぶんだけで、行数に比例して増えない。不正な JSON は検査から外さず、文字列として全体を検査する（`TestRunScansAnInvalidJSONValueAsAWholeString`）。流して検査するなら、葉のパスの組み立てごと作り直す別の項目にする。
- 初出: B-178
- 再出: 0

## R-251 `--check` で、100 種類を超えた `*` の検出が、祖先のパスにルールがあっても未マスクになる
- 対象: internal/mask/coverage.go の `Coverage.Masked`
- 指摘: 全てのパスが `$.a` のルールで覆われていても、`*` の検出があると `--check` が 1 で終わる。`*` にまとめたパスを記録して 1 つずつ突き合わせるべき。
- 却下の理由: B-179 の確定した仕様が「パスが `*` の場合は、常に未マスク」。`*` は上限を超えた時点でパスを捨てる設計（B-178。メモリを種類数の上限で抑える）なので、突き合わせる材料が無い。誤って通すより止める側に倒す。README に「100 を超えるパスは 1 つずつは確かめられない」と書いた。
- 初出: B-179
- 再出: 0

## R-252 `scan --mask-rules` が、走査しない DB や `--exclude-table` の表のルールがあると、読む前に終了コード 2 で失敗する
- 対象: internal/scanrun/scanrun.go の `Execute`（`Rules.Coverage`）
- 指摘: ダンプと共有するルールファイルに、走査する DB 以外のルールがあると `scan` が使えない。走査しない DB と表のルールは無視すべき。
- 却下の理由: B-179 の確定した仕様が「ルールファイルの読み込みと、カタログとの照合（ダンプの前の検証）は `scan-k` と同じ関数を使う」「カタログと合わないルールは 2」。`scan-k` と `dump` も同じ検証で、走査しない DB のルールは同じく誤りになる。黙って無視すると、DB 名の打ち間違いのルールが「覆い」に見える側へ誤る（黙って落とさない）。ルールは走査する DB ごとに分けるか、ダンプと同じ DB の並びで流す。
- 初出: B-179
- 再出: 0

## R-250 scan の報告のパスに、JSON のキー名がそのまま出る（キーが個人情報のとき漏れる）
- 対象: internal/scanrun/scanrun.go の `walkLeaves`、internal/mask/jsonpath.go の `JSONPathKey`
- 指摘: キー名は検査しないのに `PATH` に出るので、メールアドレスをキーにした文書では、報告にアドレスが載る。キーを伏せるか、キーが規則に当たったら隠すべき。
- 却下の理由: B-178 の確定した仕様が「報告のパスは B-169 のマスクのパスと同じ書式（`$.profile.email`、識別子にできないキーは `["key"]`）」で、パスの種類に上限（100）を置いてメモリを抑える設計。報告に出さないと約束しているのは「値、値の一部、行の位置」で、キー名は含まれない。キーを伏せると、利用者が `--mask-rules` の `paths` に書くべき場所（B-179 の突き合わせ）が分からなくなる。README の「JSON columns」に、キー名が `PATH` に出ることを書いた。
- 初出: B-178
- 再出: 0

## R-253 derive の `rows_hit` が、導出先でなく元の列の NULL で数えられ、元を NULL にすると「未使用」の警告になる
- 対象: internal/mask/plan.go の `Table`（`apply` の `hit`）、`plannedRule.from`
- 指摘: 元の列が `nullify` されると derive が NULL を書いているのに `rows_hit` が 0 になり、導出先が NULL だった行は書き換えていないのに数えられる。導出先の実際の変化で数えるべき。
- 却下の理由: B-187 の確定した仕様が「`--strict-rules` の `rows_hit` は元の列が NULL でない行の数で数える」。どの変換も出力と入力を比べず、NULL でない入力の行を数える（README の「Rule usage and `--strict-rules`」）。元の列が全行 NULL の derive は、他の変換が全行 NULL の列に掛かったときと同じく、誤りと区別できないので警告になる。README の `derive` の節に書いた。
- 初出: B-187
- 再出: 0

## R-254 derive が導出先の NULL を上書きする（他の変換は NULL を NULL のままにする）
- 対象: internal/mask/derive.go の `buildDerive` の Func、internal/mask/plan.go の `Table`
- 指摘: 導出先が NULL で元の列に値がある行に、導出した値が入る。NULL を保つべき。
- 却下の理由: B-187 の確定した仕様は「元の列が NULL なら導出も NULL」で、導出の列の元の値には触れず、導出の列は元の列の変換結果から「作り直す」もの。導出先だけ NULL の行は、元の列と整合させるために値を入れる（整合しない行を残すと検索が合わない）。README の `derive` の節に書いた。
- 初出: B-187
- 再出: 0

## R-255 derive の `lower` / `upper` が Go の大文字・小文字の対応で、サーバーの `LOWER()` と違う文字がある
- 対象: internal/mask/derive.go の `deriveSteps`（`lower`、`upper`）
- 指摘: 照合順序の対応と違う文字で、本番で合っていた検索がマスク後に合わない。ASCII 以外は拒否するか、利用者が選ぶようにすべき。
- 却下の理由: B-187 の確定した仕様が「`lower` / `upper` は Unicode の 1 文字ごとの対応（特殊な規則なし）。サーバーの `LOWER()` と一致しない文字がありうる旨を README に書く」。README の `derive` の節に書いた。
- 初出: B-187
- 再出: 0

## R-256 derive の元の列が、`DB.TABLE.*` の keep だけでは「ルールが無い」エラーになる
- 対象: internal/mask/derive.go の `checkDerive`
- 指摘: ワイルドカードの keep は「残りは変えない」という意思表示なので、元の列のルールとみなすべき。
- 却下の理由: B-187 の確定した仕様が「元の列（`from`）には、ルール（`keep` でもよい）が明示されていなければならない。ルールの無い列から導くのは、マスクし忘れと見分けがつかない」。列ごとの明示を求める設計で、ワイルドカードは「ルールの無い列」の側。README の `derive` の節に、ワイルドカードは数えないと書いた。
- 初出: B-187
- 再出: 0

## R-257 `scan_replace` だけの列が、`scan --check` で「覆われていない」と報告される
- 対象: internal/mask/coverage.go の `transforms`（`Transform.Partial`）
- 指摘: 規則が一致した検出は置換されるので、覆いとみなすべき。`scan_replace` だけでは `--check` を通せない。
- 却下の理由: B-188 の確定した仕様が「B-179 は `scan_replace` を覆いとみなさない」。置換されなかった一致（許可リスト、規則に当たらない値）が残りうるので、`scan_replace` は漏れが無い保証にならない。`--check` を通すには、全体を変える変換（`fixed`、`hash_keep_shape` など）か、`keep` の判断を別に書く。README の「Unmasked findings」に書いた。
- 初出: B-188
- 再出: 0

## R-258 `scan_replace` の `rows_hit` が、NULL でない行でなく、置換した行の数になる
- 対象: internal/mask/plan.go の `Table`（`ownHits`）、internal/mask/scanreplace.go
- 指摘: 他の変換と意味が違う。一致が無い自由記述の列が「matched no row」の警告になり、規則が未使用に見える。
- 却下の理由: B-188 の確定した仕様が「`rows_hit` は、その列で 1 か所以上を置き換えた行の数。自由記述の列で一致が 1 つも無いと警告になる旨を README に書く（誤りと区別できないため）」。README の `scan_replace` の節に書いた。
- 初出: B-188
- 再出: 0

## R-259 `useDefault` で、同じ `id` の組み込み・標準ルールの並びが、コメントや README と食い違う
- 対象: internal/scan/builtin.go の `applyExtend`（標準ルールと組み込みルールの重複の除去）
- 指摘: 置き換えるルールが置き換えられるルールの位置に入ると書いてあるのに、実際は標準ルールの後ろに並ぶ。
- 却下の理由: 設計書 20.7 の確定した仕様が「同じ `id` は強いほうが弱いほうを置き換え、置き換えたルールは強いほうの位置に並ぶ（標準、組み込み、利用者のルールの順）」で、コードはそのとおり。`TestUseDefaultAddsTheStandardRulesBelowTheUsersOwn` が並びを固定している。README は並びを約束していない。
- 初出: B-204
- 再出: 0

## R-260 `--keep-daily` のリモート削除が、リモートの先頭がローカルで消した時点と同じかを確かめない
- 対象: internal/gitgen/keep.go の `DeleteRemote`
- 指摘: 別のマシンがリモートの同名ブランチを進めていても、名前だけで消えるので、見ていない作業を消す。`--force-with-lease` を使うべき。
- 却下の理由: B-224 の確定した仕様（設計書 6.5）が「リモートから消すのは、この実行でローカルから消したものだけ」で、1 つのリモートへ書くのは 1 台のマシンだけとしている（設計書 12 節）。複数の書き手は対象外で、ツールは世代を保持数で整理する権限を持つ。
- 初出: B-224
- 再出: 1（2 回目のレビューで再出。`DeleteRemote` にコメントを足した）

## R-261 `--keep-daily` で、ローカルで消したあとに `gc` や push が失敗すると、リモートの古い世代が残り続ける
- 対象: internal/gitgen/commit.go の `Commit`（`pruneDaily` の呼び出し）、internal/gitgen/keep.go の `pruneDaily` と `DeleteRemote`
- 指摘: 消した名前のリストがメモリにしかないので、削除のあとで失敗すると、次の実行はリモートの古い世代を知らず、残り続ける。`ls-remote` と保持数からリモートの消すものを決めるべき。`pruneDaily` が途中で失敗したときも、消した分が捨てられる。
- 却下の理由: B-224 の確定した仕様（設計書 6.5）が「リモートから消すのは、この実行でローカルから消したものだけ」で、ローカルに無いだけのリモートのブランチを消さないことで、新しいマシンの空のリポジトリがリモートの世代を全部消さないようにしている。リモートの数から消す案は、この仕様に反する。順序は「記録、削除、`gc`、push、リモートの削除」で確定している。消し残しは `git push REMOTE --delete` で手で消す、と README の「Old generations」と「Failure handling」に書いてある。
- 初出: B-224
- 再出: 0

## R-262 `--keep-weekly` の週次ブランチの push が、リモートの先頭を確かめずに force で上書きする
- 対象: internal/gitgen/push.go の `Push`（`+` の refspec）
- 指摘: 別のマシンが同名の週次ブランチを push していても、黙って上書きする。`--force-with-lease` を使うべき。
- 却下の理由: B-225 の確定した仕様（設計書 6.4・7.2 の手順 8）が、週次は同じ週の途中の実行で作り直されて親が root のまま先頭が変わるので、`+refs/heads/weekly/…` の force で送る（ツールが管理する名前に限る）としている。1 つのリモートへ書くのは 1 台のマシンだけ（設計書 12 節、README の `--git-push`）で、R-260 と同じ前提。force を許すのは `^weekly/\d{4}-W\d{2}$` に一致する名前だけで、日次は force しない（`TestPushWeeklyDoesNotForceDaily`）。
- 初出: B-225
- 再出: 1（2 回目のレビューで再出。R-262 は過去の週の週次も force で送ることへの指摘、R-263 は同じ順序への指摘。`Push` と `Commit` にコメントがある）

## R-263 週次ブランチの更新が、保持数の検査（`planPrune`）より前で、検査が拒否した実行でも週次が動く
- 対象: internal/gitgen/commit.go の `Commit`（`writeWeekly` と `planPrune` の順）
- 指摘: 検査が失敗する実行でも、その週の週次ブランチが書き換わる。先に検査すべき。
- 却下の理由: 設計書 7.2 の手順は「日次、週次、保持数を超えたブランチの削除」で確定している。日次も同じ順で、検査の拒否は「世代を記録したあと、削除の前」に起きると README の「Failure handling」に書いてある。週次のコミットは日次の先頭から決まるので、書き換わっても同じ内容で、再実行で変わらない。消えるものはない。
- 初出: B-225
- 再出: 1（2 回目のレビューで再出。R-262 は過去の週の週次も force で送ることへの指摘、R-263 は同じ順序への指摘。`Push` と `Commit` にコメントがある）

## R-264 `--no-data-table` の表が外部キーの親だと、子の列の変換の検査が黙って緩む
- 対象: internal/mask/validate.go の `checkKeys`、`rowsNotOutput`
- 指摘: 親が NoData の表だと、親の行が出力に無いのに、子の外部キー列への規則が検証を通りうる。
- 却下の理由: 通らない。`rowsNotOutput` が親を「出力に行が無い表」として扱うので、`parentTable` が空になり、`keyError` で「parent table ... is not in the dump」のエラーになる（`--exclude-table` の親と同じ。internal/mask/domain_test.go の `TestForeignKeyParentExcludedChildIsNotSeen` と対）。安全側のエラーで、黙って緩むことはない。文面が「not in the dump」なのは `--exclude-table` と共通で、好みの問題。
- 初出: B-120
- 再出: 0

## R-265 `--no-data-table` の表が非 InnoDB のとき、ロックの判断から外れるのではないか
- 対象: internal/source/connect.go の `firstNonInnoDB`、README の「Excluding tables」
- 指摘: ロックの判断が除外や読んだ行を見ていれば、MyISAM の NoData の表でロックを取らなくなる。
- 却下の理由: `firstNonInnoDB` は `information_schema.TABLES` の全ての基底表を、`ExcludeTables` も `NoDataTables` も見ずに数える（クエリに除外の条件が無い）。NoData の表も数えるので、README の記述のとおり。
- 初出: B-120
- 再出: 0

## R-266 `--no-data-table` の表に `Def` が無く、カタログを読む新しい処理が黙って空の表とみなす
- 対象: internal/source/objects.go の `Objects`、internal/mask/validate.go の `rowsNotOutput`
- 指摘: NoData の `Object` は `Def` を持たないので、`NoData` の確認を忘れた処理は、列の無い表として黙って飛ばす。
- 却下の理由: 規則は NoData の表を指名できない（`lookupTable` が拒否）ので、列を読む理由が今は無い。`lookupTable`、`CheckStrictColumns`、`QuasiTables`、外部キーの 2 か所は、どれも `rowsNotOutput` を通す（`TestRuleOnNoDataTableIsRejected`、`TestStrictColumnsSkipsNoDataTable`、`TestCatalogTables` で確かめる）。将来の処理への推測で、今の失敗の筋道が無い。`Excluded` の表も同じ作り。
- 初出: B-120
- 再出: 0

## R-267 `firstNonInnoDB` が `LIMIT 1` をやめ、非 InnoDB の表を全部読む
- 対象: internal/source/connect.go の `firstNonInnoDB`、`nonInnoDBTables`
- 指摘: ダンプの経路が、先頭の 1 件のために全ての非 InnoDB の表の行を読む。
- 却下の理由: 設計書 13.7 の【決定】「`firstNonInnoDB` の『最初の 1 つ』を『全部』にした版を足す」と B-121 の仕様（結果の列を返す関数と、先頭を返す包み）そのもの。読む行は `information_schema.TABLES` の、非 InnoDB の基底表だけで、その表はどのみちダンプする。ダンプの経路は `Open` の 1 回（並列では 2 回）。
- 初出: B-121
- 再出: 0

## R-268 C04・C05・C07 の `Finding.Object` に DB 名が入らない
- 対象: internal/source/catalog.go の `tableTypeFindings`、`columnVisibilityFindings`、internal/source/dialect.go の `viewDefinitionFindings`
- 指摘: 複数 DB の検査で、同じ名前の表やビューを見分けられない。
- 却下の理由: `Snapshot` は 1 つの DB（`s.name`）を持ち、DB 名は呼び出し側が持つ。`Object` の形（`schema.table` など）は、`check` の出力を作る B-122 で決める。この項目は動作を変えずに判定を分けるだけで、ダンプは `Message` しか使わない。
- 初出: B-121
- 再出: 0

## R-269 submodule を出力先にすると、別のリポジトリの設定・オブジェクトに触れる
- 対象: internal/gitgen/preflight.go の `ownGitDir`、internal/gitgen/commit.go の `setUpRepo`
- 指摘: submodule の `.git` はファイルで、親のリポジトリの設定・`info/*`・reflog・`gc` を変えうるため、事前検査で拒むべき。
- 却下の理由: submodule の git ディレクトリは `.git/modules/<名前>` にあり、`--git-dir` と `--git-common-dir` が同じ（共有しない）。`setUpRepo` と `gc` が触るのは、その submodule 自身の設定とオブジェクトだけで、親のリポジトリには届かない。共有するのは linked worktree で、こちらは `ownGitDir` が拒む（`TestPreflightLinkedWorktree`）。submodule を拒む根拠をコードの挙動から示せない。
- 初出: B-226
- 再出: 0

## R-270 往復の判定の `<cs>_bin` の比較が PAD SPACE で、割り当てのない符号を「等しい」と見逃しうる
- 対象: internal/source/charset.go の roundTrips（`lostCheckSelect` が使う）
- 指摘: `CONVERT(CONVERT(v USING utf8mb4) USING <cs>) COLLATE <cs>_bin = v COLLATE <cs>_bin` は照合順序を通すので、等しくないバイト列を等しいと見て、`Original()` を付けずに `?` のまま出すことがある。
- 却下の理由: 設計書 11 節の確認済みの式そのもの（B-118）。`_bin` の照合順序が等しいと見る差は、末尾の空白の数だけ（PAD SPACE）で、往復で値が末尾の空白だけ変わる変換はない（変換は 1 文字ごとで、空白は 0x20 のまま戻る）。割り当てのない符号は `?`（0x3F）などの別のバイトになり、`_bin` でも等しくならない。5 つの文字集合の固定の符号（`TestUnassignedCodesAreReadAsOriginalBytes`）と、末尾の空白を含む値で確かめた。
- 初出: B-233
- 再出: 0

## R-271 `check` が拒否した版では、セッション設定（`pinSession`）を入れないまま C02 と C14 を実行する
- 対象: internal/source/inspect.go の `inspect`（`dialectFor` が失敗したときの分岐）
- 指摘: 拒否した版（5.4 以前など）では `sql_mode` や文字セットが固定されず、後の問い合わせの結果がダンプと変わりうる。
- 却下の理由: 設定が決まるのは方言で、拒否した版には方言がない。その後の問い合わせは `SHOW SESSION STATUS WHERE Variable_name = 'Ssl_version'` と `information_schema.SCHEMATA` の名前の一致だけで、`sql_mode`（`ANSI_QUOTES`、`NO_BACKSLASH_ESCAPES`）にも文字セットにも依存しない（識別子の引用も、文字列の連結もない）。この版でダンプが拒否されることは C01 の error として出る（設計書 13.4）。
- 初出: B-122
- 再出: 0

## R-272 `--latin1-as-utf8` の `*` を含む指定が `latin1` の列に 1 つも当たらないと、実行全体がエラーになる
- 対象: internal/latin1/latin1.go の `resolveOne`（`matches no latin1 column`）
- 指摘: `*.*.*` を毎回付けるスクリプトが、`utf8mb4` に移行済みの DB で止まる。警告にすべき。
- 却下の理由: 設計書 14.3 の【決定】「`latin1` の列が 1 つもなければ、エラーにする」と、B-125 の仕様（`*` を含む指定で `latin1` の列が 1 つもなかった、はエラー）に書いてある。指定の間違いを黙って無視しない（`CLAUDE.md` の「黙って落とさない」）ための決定で、警告にはしない。
- 初出: B-125
- 再出: 0

## R-273 `--latin1-as-utf8` の「`latin1` の列が 1 つもない」は、指定ごとでなく全体の合計で判定すべき
- 対象: internal/latin1/latin1.go の `Resolve`（指定ごとに `resolveOne` を呼ぶ）
- 指摘: 別の指定が `latin1` の列に当たっているのに、`*` を含む別の指定が何にも当たらないだけで実行が止まる。設計書 14.3 の文は合計の意味にも読める。
- 却下の理由: B-125 の仕様が「`*` を含む指定で `latin1` の列が 1 つもなかった、はエラー」と、指定ごとに書いている（`docs/backlog-done.md` ではなく、完了前は BACKLOG.md の B-125）。指定の間違いを黙って無視しない決定で、R-272 と同じ理由。
- 初出: B-125
- 再出: 0

## R-274 近い組を貪欲に選ぶので最小の差分ではないのに、`Exact: true` を返す
- 対象: internal/summary/compare.go の `search` / `searchWithin`、`Result.Exact`
- 指摘: 重複する行（空行など）があると、近い行を取り違えて余分な +1/−1 が出ても `Exact` は立ったままになる。
- 却下の理由: 設計書 15.4 の本文（【決定】の印は付いていない）は「食い違ったら、前方の限られた窓の中で、次に一致する行を探す」で、最小の編集距離を求める方式ではない。`Exact` は「窓を超えて探すのをやめたか」だけを表す（15.4）。重複する行が多い `schema` などは行の移動を +1/−1 と数えるのが、要約（参考の情報）の仕様である。
- 初出: B-129
- 再出: 0

## R-275 片方の流れが窓の中で終わり、もう片方が長いとき、`Exact: false` になる
- 対象: internal/summary/compare.go の `search`（`foundLimit`）
- 指摘: 片方が尽きていて、もう片方に一致が見つからないなら、数は正確なのに `exact: false` になる。
- 却下の理由: 設計書 15.4 の本文（【決定】の印は付いていない）は「上限でも見つからなければ、そこで探すのをやめ、…`exact: false` を付ける」。窓の外（長い側の上限より先）に一致があるかを調べていないので、正確とは言えない。片方が空のとき（`TestCompareLongOneSidedStaysExact`）と、両方が窓の大きさちょうどで終わるとき（`TestCompareEndsExactlyAtWindow`）は `exact` のままになる。この理由は、長い側が窓の先まで続く場合にだけ当てはまる。
- 初出: B-129
- 再出: 0

## R-276 部品の番号の先頭の 0 が、書き出しの桁数より多いファイル名を、部品として受け入れる
- 対象: internal/naming/parse.go の `parsePartNumber`
- 指摘: `dataFileParts` は番号を 4 桁以上で埋めるので、5 桁以上で先頭が 0 の名前（`00000001`）は書き手が作らない名前であり、拒否すべき。
- 却下の理由: 桁数は、番号の値ではなく、そのテーブルの部品の総数の桁数で決まる（`dataFileParts` の `width := max(minPartDigits, len(fmt.Sprint(n)))`）。12000 個に分けたテーブルの 1 番は `00001` で、先頭の 0 は正しい名前である。先頭の 0 を拒否する規則を入れると `TestParseFileInvertsPlanNames` が落ちた。
- 初出: B-130
- 再出: 1（2 回目のレビューで「番号の桁数が、その番号の値の桁数より少ない名前を拒否する」形で再び出た。値の桁数ではなく総数で決まるので同じ理由で却下）

## R-277 `endedByTerminator` が自前の判定で、`flag` パッケージとずれると位置引数を取りこぼす
- 対象: cmd/mysqldance/interspersed.go の `endedByTerminator`
- 指摘: `fs.Parse` が `--` で止まったかを、読み取り済みの引数を自前でたどって推測している。`-name=value`、`-bool=false`、`Lookup` で見つからない名前、独自の `flag.Value`（`--latin1-as-utf8` など）でずれるのではないか。
- 却下の理由: `flag` パッケージが次の引数を値に取るかは、「`=` を含まない」かつ「値が `IsBoolFlag()` を持たない」だけで決まる（`FlagSet.parseOne`）。`endedByTerminator` は同じ 2 つの条件だけを使う。`-name=value` と `-bool=false` は `=` を含むので 1 つだけ読む。独自の `flag.Value`（`fs.Var`）は `IsBoolFlag` を持たないので、`flag` パッケージと同じく次の引数を値に取る。`Lookup` で見つからない名前は、`Parse` が既にエラーにしているので、ここには来ない。`fs.Arg(0)` を元の引数と比べる案は、`-o --` の値の `--` と終端の `--` を区別できない。`TestParseInterspersed` に、値が `--` のとき、`fs.Var` のフラグの後の `--` を入れてある。
- 初出: B-134
- 再出: 0

## R-278 位置引数の後ろの綴り違いのフラグが、データベース名ではなく使い方の誤りになる
- 対象: cmd/mysqldance/main.go の parseArgsTo、cmd/mysqldance/interspersed.go の `parseInterspersed`
- 指摘: これまで `mydb -x` は DB 名が 2 つ（`mydb`、`-x`）だった。今は `-x` がフラグとして解析され、使い方の誤りになる。挙動の変更ではないか。
- 却下の理由: B-134 の確定した仕様そのもの（位置引数とフラグを混ぜて書ける。`--` の後だけが全て DB 名）。`-` で始まる DB 名は `--` の後に書く。以前の挙動は、README の Limitations に書いた「DB が見つからない」という分かりにくいエラーの原因だった。
- 初出: B-134
- 再出: 0

## R-279 `--jobs` で大きい表から先に読むと、複数の表が失敗したときに報告されるエラーが実行ごとに変わりうる
- 対象: internal/dump/dump.go の `readOrder`、`eachTable`、`firstError`
- 指摘: 読み始める順が `TABLE_ROWS`（実行のたびに推定し直される）で決まるので、同じデータでも、最初の失敗が他の表を止める時点が変わり、報告されるエラーが変わる。
- 却下の理由: `--jobs` が 2 以上のとき、複数の表が失敗した場合にどれが報告されるかは、もともとタイミングで決まる（`firstError` のコメントと `TestJobsErrorIsTheFirstTableInOrder` が「実エラーのどれか」を仕様として確かめている）。読む順は、そのタイミングを決める要因の 1 つが増えただけで、行が多い表のエラーが報告されやすくなる偏りは出る（タイミングに左右されるので、テストでは固定できない）。出力ファイルの内容と、表の順に行う検査（警告を含む）は変わらない（決定性の不変条件は成功した出力についてのもの）。書き出しの警告（`writer.Warner`）と「table dumped」の行は、今までも表が終わった順に出ており、その順序は読む順で変わりうる（B-137 より前からの挙動。B-244 で扱う）。`--jobs 1` は今までどおり表の順で、最初に失敗した表のエラーを返す。
- 初出: B-137
- 再出: 0

## R-280 書き出しの警告を `writeTables` の後まで保留すると、`--jobs 1` でもログの時機が変わり、失敗した実行の警告や、衝突で落ちた実行の短縮の警告が出なくなる
- 対象: internal/dump/dump.go の `writeTables`（表を順に回す 2 つ目のループ）
- 指摘: 警告は表を書き終えた直後でなく、DB の全表が終わってから出る。長い実行では最後まで見えず、後の表が失敗すると、先の表の警告は出ない。`claim` の衝突で落ちたときの短縮の警告（`warnTableShortened`）も出ない。
- 却下の理由: B-244 の確定した仕様そのもの。「書き出しの警告は表の順に出す」「失敗した実行では書き出しの警告を出さない（その実行のエラーだけが報告される）」「全表を書き終えた後に表の順で出す」。時機が変わるのは `--jobs` の値によらず同じにするため（`--jobs 1` と 2 以上でログの並びを同じにする）。短縮の警告は、書き出されるファイルについて言うもので（最終の名前は全表が終わるまで決まらない）、衝突で出力されないファイルについては言わなくてよい。次の DB や commit の失敗は、警告の後に起こりうる（R-055 と同じ扱い）。README の「Parallel reads」に書いた。
- 初出: B-244
- 再出: 0

## R-281 書き出しの警告を `writeTable` が 1 度だけ読み、`Warnings()` が安定していることを前提にしている
- 対象: internal/dump/dump.go の `writeTable`（`res.warnings = w.Warnings()`）
- 指摘: `Warnings()` が書き手の共有の領域を返すと、並列の表で内容が混ざるかもしれない。
- 却下の理由: 失敗のシナリオが推測のみ。`writer.Warner` の契約は「`Close` の後に尋ねる。警告はデータだけで決まる」で、`Warnings()` を呼ぶ位置は B-244 の前と同じ（`Close` の後、最後の失敗の点の後）。行の書き手は表ごとに作られ（`NewRowWriter`）、MySQL・SQLite・PostgreSQL のどれも表をまたぐ領域を持たない。
- 初出: B-244
- 再出: 0

## R-282 往復できない値のエラーが、行のキーの値を出力する
- 対象: internal/writer/unmappable.go の `unmappableGuard.rowName`
- 指摘: 主キーがメールアドレスなどの個人情報のとき、エラー（とログ）にキーの値が出る。
- 却下の理由: 確定した仕様の決定。B-235 は「行のキーは `TableInfo.OrderBy` の列の値」を出し、載せないのは原文のバイト列だけと決めている。キーが無ければ行番号にする。値を載せないのは警告（件数だけ）で、エラーは利用者が行を探すために値を要る。長さは `maxKeyBytes` で切る。
- 初出: B-235
- 再出: 0

## R-283 `--mask-rules` が作り直した値は、`--target sqlite` / `postgres` でエラーにも警告にもならない
- 対象: internal/writer/unmappable.go の `unmappableGuard.check`、README の Value formats
- 指摘: マスクで原文を失った値は、検出を素通りして `?` で書かれる。
- 却下の理由: B-235 の確定した前提「`--mask-rules` が値を作り直した列は原文を持たないので、エラーにも置き換えにもならない」。マスクした値は元のバイト列ではなく、`?` は失われた情報ではない。README の Value formats にも書いてある。
- 初出: B-235
- 再出: 0

## R-284 `unmappableGuard.check` が、行を描画する前に置き換えの件数を数える
- 対象: internal/writer/unmappable.go の `unmappableGuard.check`（`g.counts[i]++`）
- 指摘: 同じ行を後の列の `PostgresLiteral` が拒むと、件数だけが残って多くなる。
- 却下の理由: 行のエラーは `writeTable` の `writeErr` でその表の書き出しを止め、`tableResult` を返さない。警告は成功した表の `tableResult.warnings` からだけ `writeTables` が出す（`internal/dump/dump.go`）ので、数え過ぎた件数がログに出る経路が無い。行のエラーのあとで書き出しを続ける呼び出しも無い。
- 初出: B-235
- 再出: 0

## R-285 `utf8Catalog` が書き換えるマスク用カタログの列が、ほかの読み手と配列を共有しているかもしれない
- 対象: internal/dump/dump.go の `utf8Catalog`
- 指摘: `MaskCatalog` の `Columns` がスナップショットの表情報と同じ配列なら、`CharacterSet` の書き換えがほかの検査に漏れる。
- 却下の理由: コードで確かめた。`Snapshot.MaskCatalog`（`internal/source/maskcatalog.go`）は `Run` の呼び出しごとに `t.Columns = append(t.Columns, mask.CatalogColumn{...})` で新しい配列を作り、`Def.Columns` を値で写す。書き換えるのは `Run` が持つカタログだけで、`writeTable` が読む `TableInfo.Columns` は `markLatin1` が別に複製する。
- 初出: B-126
- 再出: 0

## R-286 要約が、データベース名の綴りの違うファイルを別の単位として数え、同じ表が `removed` と `added` に分かれる
- 対象: internal/dump/summary.go の `summarizeDB`（`unitKey` の `db`）、internal/dump/units.go の `groupUnits`
- 指摘: 前回と今回でファイル名のデータベース部分の綴り（短縮の有無、大文字小文字を分けるエスケープ）が違うと、同じ表が 1 件の `removed` と 1 件の `added` になり、行数を多く数える。
- 却下の理由: B-130 で決めた単位の分け方（`TestOwnedUnitsKeepsSpellingsOfTheDatabasePartApart`）。綴りが違えばファイル名が変わり、前回のファイルは `removeStale` が消し、今回のファイルは新しく作られる。要約が報告するのは commit が変えるファイルなので、`removed` と `added` が実際の動きと一致する。論理名で対応づけるのは、設計書 15.2 の「`removeStale` と同じ集合」に反する。（B-297 で、短縮の有無の違いはエスケープ済みの名前のハッシュで同じ単位にまとめるよう変えた。case-safe の違いは別の単位のまま。）
- 初出: B-131
- 再出: 0

## R-287 `sameFile` が、`Stat` と読み出しの間にファイルが変わると、エラーにせず `changed` と報告する
- 対象: internal/dump/summary.go の `sameFile`
- 指摘: サイズを確かめた後にファイルが伸び縮みすると、短い読み出しが「違う」になり、黙って遅い道に進む。
- 却下の理由: 前回のファイルは commit までこの実行が持つディレクトリの中にあり、README は同じ出力ディレクトリへの同時実行を禁じている（ロックで拒否する。設計書 15.8 も範囲外としている）。変わった場合も `compareFiles` が実際の内容を数えるので、報告は内容と合う。バッファの境界のテスト（`TestSummarizeFilesOfBufferSize`）で、読み出しの端の扱いは確かめた。
- 初出: B-131
- 再出: 0

## R-288 前回のファイルが読めないと、要約だけの失敗で実行全体が失敗する
- 対象: internal/dump/dump.go の Run（`summarize` の呼び出し）
- 指摘: 要約は報告なので、比較の失敗は警告に下げ、ダンプは続けるべき。
- 却下の理由: 確定した仕様。設計書 15.6 の 2 は「`--summary` は明示して頼まれたものなので、比較できなかったのに黙ってダンプだけ成功させない」と決め、B-131 の受け入れ条件（比較が失敗すると前回のダンプが残り、コールバックは呼ばれない）も同じ。`TestRunSummaryFailureLeavesEarlierDump` で確かめた。要約を求めない実行は比較しないので、同じファイルで成功する。
- 初出: B-131
- 再出: 0

## R-289 `Summary` のコールバックが panic すると、最後のログ・`--strict-rules` の判定・git の世代が飛ぶ
- 対象: internal/dump/dump.go の Run（`opt.Summary(sum)` の位置）
- 指摘: コールバックを `dump finished` や git の記録の後に呼ぶか、`recover` で守るべき。
- 却下の理由: 確定した仕様。B-131 は「コールバックは commit と `removeStale` が成功した後にだけ呼ぶ」と決めており、位置はその範囲で選んだ（進捗バーを止めた後）。コールバックは呼び出し側のコードで、panic を握りつぶすと「黙って落とさない」に反する。`Options.Summary` のコメントに、panic や待ちを起こさないことを書いた。
- 初出: B-131
- 再出: 0

## R-294 同じ表の CHECK 制約名が大文字小文字だけ違うとダンプ全体が失敗する
- 対象: internal/writer/sqlite.go の writeSQLiteTable（`checkNames`）
- 指摘: SQLite は制約名を区別しないので、重複はエラーにせず、スキップか別名にすべき。
- 却下の理由: 確定した仕様。B-147 は「SQLite の制約名の衝突（同じ表の中）はエラーにする」と決めている。MySQL の制約名は大文字小文字を区別せず、スキーマ内で一意なので、MySQL では起きない。MariaDB で起きるとしても、カタログを読み違えている印なので、黙って名前を変えず、エラーにして知らせる（「黙って落とさない」）。
- 初出: B-147
- 再出: 0

## R-295 CHECK の式の外側の括弧を、変換後の文字列から `out[1:len(out)-1]` で外すのは危うい
- 対象: internal/writer/sqlitecheck.go の convertCheck（外側の括弧を外す所）
- 指摘: 変換が先頭の `(` を書き換えると、間違った文字を削る。
- 却下の理由: 失敗のシナリオを示せない。`viewConv.convert` は `(` と `)` の演算子トークンをそのまま書き、`IF(` や `CONCAT(` の書き換えは先頭の単語の後ろで起きる。`sig` の先頭が `(` で、その対の括弧が末尾なら、`out` も同じ括弧で始まって終わる。`TestConvertSQLiteCheck` の「if() becomes CASE」「parentheses that do not enclose the whole」で確かめた。
- 初出: B-147
- 再出: 1

## R-296 CHECK 制約を `NOT VALID` で出すか、外部キーと別のファイルに出すべき
- 対象: internal/writer/postgres.go の WriteConstraints / writePostgresChecks
- 指摘: PostgreSQL が拒む式や、PostgreSQL では満たさない行（大文字小文字を区別しない列の比較など）があると、`ALTER TABLE ... ADD CONSTRAINT` が失敗して `90-constraints.sql` が途中で止まり、後ろの外部キーも張られない。
- 却下の理由: 確定した仕様（B-148）そのもの。「`NOT VALID` は使わない。黙って通さない」「`<db>.90-constraints.sql` に出す」と決めている。MySQL と違う結果になりうる式は `may differ` の警告で知らせ、PostgreSQL が拒む形は許可リストで出さない。制約を検証しないまま通すと、MySQL では拒む行を PostgreSQL が受け入れて、復元結果が黙って食い違う。
- 初出: B-148
- 再出: 0

## R-297 CHECK の `ALTER TABLE` が、外部キーのように `qualified()` で表名を書いていない
- 対象: internal/writer/postgres.go の writePostgresChecks（表名の書き方）
- 指摘: 外部キーは `qualified(d.DB, t.Name)` を使うのに、CHECK は `QuotePGIdent(pgShortName(table))` で、`search_path` と二重の規則に頼る。
- 却下の理由: 失敗のシナリオを示せない。CHECK は自分の DB の表（`own`）だけを書き、`qualified` も自分の DB なら同じ `QuotePGIdent(pgShortName(table))` を返す。ファイルの先頭で `SET search_path` している（外部キーの自分側の表も同じ）。他の DB の表を書くことがないので、スキーマ名の修飾は要らない。
- 初出: B-148
- 再出: 0

## R-B148-1 PostgreSQL 向けの CHECK で、boolean 列と並ぶ演算子の反対側が括弧・関数・`AND` の式のとき拒否できない
- 対象: internal/writer/postgresview.go の checkBool（boolean 列の隣のトークンの判定）
- 指摘: `abs(qty) = flag` や `(a + b) = flag`、`qty AND flag` のように、boolean 列の隣が単純な数値・列でない形は拒否されず、PostgreSQL が復元で拒む。
- 却下の理由: ビューと同じ確定した方針（R-195）で、式の形だけで判定し、型を解決しないと分からない形は PostgreSQL の統合テストに任せる。README の PostgreSQL の節に、見えない型の食い違いは復元時に PostgreSQL が拒むと書いた。式の型を推論する変更は別の規模で、B-148 の範囲（ビューの判定の使い回し）を超える。
- 初出: B-148
- 再出: 0

## R-298 `convertCheck` に `pgDialect` と `env == nil` を渡すと nil 参照になる
- 対象: internal/writer/sqlitecheck.go の convertCheck（`env`）
- 指摘: `env` が PostgreSQL のときだけ必要という決まりが慣習でしかなく、取り違えると panic する。
- 却下の理由: 現に呼ぶのは `writePostgresChecks`（`pgCheckContext` が必ず `env` を返す）と SQLite のライタだけで、取り違える呼び出しはない。ビューの `convertView` も同じ作り（`env` は PostgreSQL のときだけ）。呼び出しが 2 か所しかない内部関数に、使われない検査を足す変更は好みの問題。
- 初出: B-148
- 再出: 0

## R-299 TiDB では非 InnoDB の表を確かめずにロックを省く
- 対象: internal/source/connect.go の `start`（`noGlobalLock` のとき `firstNonInnoDB` を呼ばない）
- 指摘: TiDB の表はすべて InnoDB という前提がコードで確かめられておらず、非 InnoDB の表があっても警告なしにロック無しで読む。
- 却下の理由: TiDB は `FLUSH TABLES WITH READ LOCK` を拒否するので、`firstNonInnoDB` で見つけてもロックは取れない。非 InnoDB の表が現れても黙ってはいない: `catalog.go` の `Tables` が、`--no-lock` なしで未ロックの非 InnoDB の表を見つけるとエラーにし、`--no-lock` のときは警告する（`TestTiDB` 系ではなく既存の `TestNonInnoDBTableWithoutLock` / `TestWarningsNonInnoDB` と同じ経路）。TiDB が `ENGINE=MyISAM` を InnoDB にすることは設計書 11 節の B-070 で確認済み。ロックを省く仕様は B-149 の【決定】。
- 初出: B-149
- 再出: 0

## R-300 `MentionsDB` が `NEW` / `OLD` や変数名・ラベルを DB 名と取り違えて誤検出する
- 対象: internal/schemafile/qualifier.go の MentionsDB
- 指摘: DB 名が `new` / `old` だと、トリガーの `NEW.col` / `OLD.col` ごとに警告が出る。変数名やラベルが DB 名と同じときも同じ。
- 却下の理由: B-154 の確定した仕様が、誤検出（変数名やラベルが DB 名と同じ、など）を許し、警告の文言に「may」を使い、本体を変えないので害は警告だけ、と決めている。`NEW` / `OLD` だけを除くと、DB 名が `new` でトリガー本体が実際に `new.log` を書く場合の警告を落とす（`NEW.x` と `new.x` はサーバーも同じ綴りで読む）。README の「Database names in bodies」に誤検出の例として書いた。
- 初出: B-154
- 再出: 0

## R-B127-1 `latin1` の `TEXT` 系の列を `utf8mb4` に書き換えると、UTF-8 の値が復元で切り詰められる
- 対象: internal/latin1/rewrite.go の `CheckRewrite`（型の大きさの検査が無い）
- 指摘: `TINYTEXT` / `TEXT` / `MEDIUMTEXT` は上限がバイト数で、UTF-8 は 1 文字が最大 4 バイトなので、書き換えると復元で（非厳格の `sql_mode` により警告だけで）切り詰められる。
- 却下の理由: 指定した列の値は、もともと `latin1` の列に入った UTF-8 のバイト列で、書き換えても**バイト列は 1 バイトも変わらない**（設計書 14.2、14.5）。`TEXT` 系の上限はバイト数なので、元の列に入っていた値は書き換え後も同じ上限に収まる。増えるのは、文字数で数える `VARCHAR(n)` / `CHAR(n)` の宣言上の最大バイト数（n × 4）だけで、これは設計書 14.5 の「長さの上限」に書いたとおり、復元がエラーで止まる（静かには壊れない）。README にも書いた。
- 初出: B-127
- 再出: 0

## R-B159-1 下限を上げる指定や下限だけの指定でも、弱い接続を述べる TLS の警告が出る
- 対象: internal/source/tls.go の tlsChanged / tlsChangedWarning
- 指摘: `--tls-min-version 1.3`（下限を上げる）でも「TLS 1.0/1.1 and RSA key exchange are deprecated」と警告し、`1.0` だけの指定でも「no forward secrecy」と出る。
- 却下の理由: B-159 の確定した仕様が「どちらかが既定から変わったとき `slog.Warn` を 1 回出す」「文面は設計書 18.4 の案を使う」と決めている。警告は接続の結果ではなく、緩めるためのフラグの説明。
- 初出: B-159
- 再出: 0

## R-B160-1 `.gz` の 3 バイトで DB 名の短縮が変わると、PostgreSQL の外部キーが入るファイルが圧縮なしと変わる
- 対象: internal/naming/plan.go の NewPlanWith、internal/writer/postgres.go の制約ファイルの並べ替え
- 指摘: 展開した内容が `--compress none` と一致しない端のケースがある。並べ替えには `.gz` や短縮に左右されないキーを使うべき。
- 却下の理由: 外部キーは「実際のファイル名で後に実行される方」に書かないと復元に失敗する。`.gz` を 255 バイトに数えて短縮する以上、名前の順が変わるときは中身もそれに従うのが正しく、別のキーで並べると壊れる。起きるのは、先頭が共通な 2 つの DB の片方だけが `.gz` で短縮される場合（長い表名があれば、エスケープ後 120 バイト程度の DB 名から）だけで、README の「Compressed output」に例外として書いた。
- 初出: B-160
- 再出: 0

## R-B160-2 圧縮しない実行でも、出力ディレクトリの `<db>.*.sql.gz` を削除する
- 対象: internal/naming/plan.go の isOwned
- 指摘: 以前は無視していた利用者の控え（`gzip -k` など）が消える。同じ名前のシンボリックリンクがあると実行が失敗する。
- 却下の理由: B-160 の確定した仕様の前提と設計書 19.8 (1) が、`.sql.gz` を自分のファイルにすると決めている（残すと両方が復元されてデータが二重に入る）。README の「Re-dumping and removing stale files」に注意を書いた。
- 初出: B-160
- 再出: 0


## R-B161-1 アーカイブの一時ディレクトリのハッシュを、名前を小文字化して作る
- 対象: internal/dump/archive.go の archiveTempDir
- 指摘: 大文字小文字を区別しないファイルシステムでは、`Dump.tar` と `dump.tar` が同じアーカイブとロックなのに一時ディレクトリが別になり、強制終了した実行の残りが消えない。
- 却下の理由: 小文字化すると、区別するファイルシステムで別のアーカイブ（ロックも別）が一時ディレクトリを共有し、実行中の他方の一時ファイルを掃除する（B-161 の確定した仕様「掃除の対象をそのアーカイブのものだけにする」に反する）。残るのは同じ綴りの次の実行まで消えないことだけで、出力は壊れない。README の「Failure handling」に、綴りが同じ実行が消すと書いた。
- 初出: B-161
- 再出: 0

## R-B283-1 左辺の TRUE / FALSE と数の組など、boolean 列を含まない組を判定しない
- 対象: internal/writer/postgresview_mixed.go の judge / judgePairs
- 指摘: `true in (flag, 1)` や `true between flag and 1` は、PostgreSQL が `true = 1` を拒否するが、警告なしで出力する。
- 却下の理由: B-283 の決定は「boolean 列と、数のリテラルか boolean でない列の組」を 1 組ずつ判定し、型は推論しない。`(true, 1)` は boolean 列を含まない。残る穴として設計書 21.6 と `README.md` に書いた。
- 初出: B-283
- 再出: 0

## R-B283-2 サブクエリ・派生テーブルの中の組と、サブクエリが出す列・行・`case null` は判定しない
- 対象: internal/writer/postgresview_mixed.go の inElements / predicateLeft / caseOperands
- 指摘: サブクエリの中の `a in (flag, 2)`、`a in (select flag from t)`、`(a, flag) in ((1, 1))`、`case null when flag` は、PostgreSQL が拒否するが警告なしで出力する。
- 却下の理由: 混在は表が解決できる boolean 列だけで判定する（B-218。設計書 21.6）。サブクエリの中の列は解決しない（B-220）。B-283 の決定は型を推論しない。残る穴として設計書 21.6 と `README.md` に書いた。
- 初出: B-283
- 再出: 0

## R-B283-3 CHECK 制約には、単純な CASE / IN / BETWEEN の組の判定がない
- 対象: internal/writer/sqlitecheck.go の convertCheck
- 指摘: `CHECK (a in (flag, 2))` などは警告なしで出力され、PostgreSQL への復元が止まる。
- 却下の理由: B-283 はビュー向けの項目で、変更の前から出力していた。`README.md` の CHECK 制約の節に書いた。
- 初出: B-283
- 再出: 0

## R-B288-1 boolean 列と同じ名前の非 boolean 列をビューから読む形は、列名だけでは拒否しない
- 対象: internal/writer/postgresview.go の checkBool / checkSharedName
- 指摘: ビューが素通しする `VARCHAR` などの列が別の表の boolean 列と同じ名前だと、今まで拒否していた `flag + 1`、`SUM(flag)` などが出力され、PostgreSQL の復元が止まる。
- 却下の理由: B-288 の決定は、素通しの列を型を問わず記録して表の列と同じに扱う。表の `VARCHAR` の列もこの形を出力する。残る穴として設計書 21.6 と `README.md` に書いた。
- 初出: B-288
- 再出: 0

## R-B219-1 グループ化した列だけの式は、型が合わなくても出力する
- 対象: internal/writer/postgresview.go の checkBranchGroupBy / ungroupedSelected
- 指摘: `GROUP BY n`（整数列）の `UPPER(n)` のような型の合わない式は、今までグループ化の検査で拒否していたが、出力され、PostgreSQL の復元が止まる。
- 却下の理由: B-219 の決定は、式の中の列がグループ化されているかだけで判定する。型は推論しない（設計書 21.4）。`GROUP BY` のないビューは同じ形を今も出力する。残る穴として設計書 21.6 に書いた。
- 初出: B-219
- 再出: 0

## R-B296-1 `--target cockroachdb` でも、CHECK 制約の IN リストは型を判定しない
- 対象: internal/writer/postgres.go の writePostgresChecks
- 指摘: `CHECK (a IN (flag, 2))` などは CockroachDB が拒否し、`ADD CONSTRAINT` で復元が止まる。
- 却下の理由: B-296 の確定した仕様は、`postgres` との違いをインデックスとビューの 2 つだけにする。`README.md` の「CockroachDB output」に書いた。
- 初出: B-296
- 再出: 0

## R-B296-2 `--target cockroachdb` の IN リストで、型の分からない要素があっても一律には警告しない
- 対象: internal/writer/postgresview_cockroach.go の checkCockroachDBInList
- 指摘: 式や文字列リテラルと型の分かる列が混ざるリスト、サブクエリ・派生テーブルの中のリストは、CockroachDB が拒否しうるのに警告なしで出力する。
- 却下の理由: 型を推論しない方針（R-B283-1、R-B283-2）。一律に警告すると `d IN ('2020-01-01', e)` のような通る形にも出る。警告は boolean と並ぶ形だけにし、残る穴は `README.md` の「CockroachDB output」に書いた。
- 初出: B-296
- 再出: 0

