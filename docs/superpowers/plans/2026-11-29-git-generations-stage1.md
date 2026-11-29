# git 世代バックアップ 第 1 段階 実装計画

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `--git-commit` と `--git-push` で、ダンプの成功後に日次ブランチ（`daily/YYYY-MM-DD`）へ世代を記録し、リモートへ送る。削除・週次・`--keep-*` は含まない（第 2 段階）。

**Architecture:** 新しい `internal/gitgen` が `git` を exec で呼び、事前検査（`Preflight`）、記録（`Commit`）、送信（`Push`）を提供する。`dump.Run` は、DB につなぐ前に `Preflight`、ダンプの成功後（`dump finished` の後）に `Commit` と `Push` を呼ぶ。`cmd/mysqldance` はフラグを `dump.Options.Git` に渡す。

**Tech Stack:** Go（標準ライブラリのみ。新しい依存は足さない）、実機の `git`（テストは `git` が無ければ skip）。

**Spec:** `docs/superpowers/specs/2026-11-27-git-generations.md`（以下「設計書」。節番号はこの文書のもの）

## Global Constraints

- コメントとログは英語。`README.md` は英語。
- 出力ファイルの決定性は変えない。世代の tree は同じデータなら同じになる（設計書 2 節）。
- 利用者のブランチ・タグ・別の ref を動かさない・消さない（設計書 2 節）。
- 黙って落とさない: 無視ルールでインデックスに入らなかった書き出しファイルはエラー（設計書 6.3 の 2）。
- commit は `git commit-tree` + `git update-ref`。`git commit` は使わない。フックと署名は効かない（設計書 6.3 の 5）。
- 日時は UTC。コミットの日時は `@<unix秒> +0000` で渡す（設計書 10 節）。
- `git` は `git -C <出力先>` で呼び、`GIT_DIR`、`GIT_INDEX_FILE`、`GIT_WORK_TREE` を環境から外す（設計書 10 節）。
- 終了コードは 0 と 1 だけ。
- 出力の形式を変える変更なので、`README.md` の該当節を同じ変更で更新する（`CLAUDE.md`）。コミット前に `task check`。`internal/dump` を変えたので `task test:integration` も通す。
- 新機能はテストを先に書く。PR 番号をファイルに書かない（メモリの規則）。

## Review Focus

- 出力先が symlink 経由（macOS の `/tmp` など）: `show-toplevel` の比較は `EvalSymlinks` した実パスで行う。Task 1 のテスト。
- 出力先のパスが空白・非 ASCII・`-` で始まる: `-C` と `--` で渡す。Task 1 のテスト。
- 実行のホストのタイムゾーンが UTC でない、または UTC の日付境界の直前（`23:59:59Z`）: ブランチ名は UTC の日付。Task 2 のテスト。
- `git init` 直後で HEAD が未作成（unborn）のリポジトリ、またはツールでない既存の `.git`（空のクローン）: 初回の世代が作れる。Task 2 のテスト。
- ファイル名に空白・非 ASCII・引用符が入る: `ls-files -z` で突き合わせ、`add` は `-A` のみ。Task 2 のテスト。

---

### Task 1: git の呼び出しと事前検査（`internal/gitgen`）

**Files:**
- Create: `internal/gitgen/git.go`, `internal/gitgen/names.go`, `internal/gitgen/preflight.go`
- Test: `internal/gitgen/preflight_test.go`, `internal/gitgen/gittest_test.go`（テスト用の補助）

**Interfaces:**
- Produces:
  ```go
  // Options configures the generation step. Dir is the output directory.
  type Options struct {
      Dir     string
      Message string           // commit message; Run fills the default
      Push    bool
      Remote  string           // used when Push is set; "origin" when empty
      Now     func() time.Time // nil means time.Now; the value is used in UTC
      Log     *slog.Logger     // nil discards
  }
  func DailyBranch(t time.Time) string            // "daily/2026-11-28" (UTC)
  func IsManagedBranch(name string) bool           // ^daily/\d{4}-\d{2}-\d{2}$ (weekly joins in stage 2)
  func Preflight(ctx context.Context, o Options) error
  ```
  内部: `type repo struct{ dir string }` と `func (r repo) git(ctx context.Context, args ...string) (string, error)`（標準出力を TrimSpace して返す。失敗は stderr を含むエラー）、`func (r repo) gitEnv(ctx, env []string, stdin string, args ...string)`（Task 2 が日時・作成者の環境変数を足すために使う）。

- [ ] **Step 1: テストの補助を書く** — `gittest_test.go`: `requireGit(t)`（`exec.LookPath("git")` が無ければ `t.Skip`）、`initRepo(t, dir)`（`git init -q -b main`、`user.name` と `user.email` を `git config` で設定）、`runGit(t, dir, args...) string`。テスト内の git は `HOME` を `t.TempDir()` に、`GIT_CONFIG_NOSYSTEM=1` にして、利用者の設定に左右されないようにする。

- [ ] **Step 2: 失敗するテストを書く** — `preflight_test.go`。各テストは `Preflight(ctx, Options{Dir: dir})` を呼ぶ。

  | テスト名 | 状況 | 期待 |
  | --- | --- | --- |
  | `TestPreflightOK_NewDir` | 出力先が存在しない（親は一時ディレクトリ、リポジトリの外） | nil。出力先は作られない |
  | `TestPreflightOK_OwnRepo` | 出力先が `git init` 済みで ID 設定あり | nil |
  | `TestPreflightNestedRepo` | 出力先が別のリポジトリの下（`.git` は親にある） | エラー。文言に `own repository` を含む |
  | `TestPreflightNestedRepo_MissingDir` | 出力先が無く、最も近い存在する親が別のリポジトリの中 | 同上 |
  | `TestPreflightSymlinkedDir` | 出力先が symlink 経由で、実体は自分のリポジトリの最上位 | nil |
  | `TestPreflightNoIdentity` | `user.name` と `user.email` が無い（`GIT_CONFIG_GLOBAL=/dev/null` と空の HOME） | エラー。文言に `user.name` を含む |
  | `TestPreflightRefConflict` | ブランチ `daily` が既にある | エラー。文言に `daily` を含む |
  | `TestPreflightRebaseInProgress` | `.git/rebase-merge` ディレクトリがある | エラー |
  | `TestPreflightIndexLock` | `.git/index.lock` がある | エラー |
  | `TestPreflightRemoteMissing` | `Push: true` で `origin` が無い | エラー。文言に `origin` を含む |
  | `TestPreflightRemoteDefaultsToOrigin` | `Push: true`、`Remote: ""`、`origin` あり | nil |
  | `TestPreflightPathWithSpacesAndDash` | 出力先が `-x y/ünï` のようなパス | nil |
  | `TestPreflightNoGit` | `PATH` を空にする（`t.Setenv("PATH", "")`） | エラー。文言に `git` を含む |

- [ ] **Step 3: 失敗を確かめる** — `go test ./internal/gitgen/ -run Preflight` が、未定義のためコンパイルに失敗する。

- [ ] **Step 4: 実装** — `git.go`: 上の `repo.git` / `gitEnv`。呼び出しは `exec.CommandContext(ctx, "git", "-C", r.dir, args...)`、環境は `os.Environ()` から `GIT_DIR`、`GIT_INDEX_FILE`、`GIT_WORK_TREE` を除く。`names.go`: `DailyBranch`（`t.UTC().Format("daily/2006-01-02")`）、`IsManagedBranch`（`regexp`）。`preflight.go` の検査は、設計書 7.2 の手順 1 の順に行う。
  - `git` が `PATH` にある（`exec.LookPath`）。
  - 出力先が存在するなら `EvalSymlinks` した実パスで、存在しないなら最も近い存在する親で調べる。出力先に `.git` がある場合は `git rev-parse --show-toplevel` を `EvalSymlinks` したものが出力先と一致すること。`.git` が無い場合は、最も近い存在する親で `rev-parse --show-toplevel` が**失敗する**こと（成功したら入れ子なのでエラー）。文言は `the output directory must be the top of its own git repository (...)` の形。
  - `.git` がある場合のみ: `git var GIT_AUTHOR_IDENT` / `GIT_COMMITTER_IDENT` が失敗したらエラー（`user.name` と `user.email` を名指し）。`.git` が無い場合は、`git init` 後の設定が `git var` で決まるので、一時的な環境ではなく、`git config --get user.name` / `user.email`（出力先が無ければ親のディレクトリで、グローバル設定を含めて）で調べる。
  - `refs/heads/daily` または `refs/heads/weekly` がブランチとして存在する（`git show-ref --verify --quiet`）。
  - `git rev-parse --git-path` で得た `rebase-merge`、`rebase-apply`、`MERGE_HEAD`、`index.lock` のどれかが存在する。
  - `Push` のとき、`git remote get-url <remote>` が成功する（`.git` が無い場合は `git init` 後にリモートは無いので、リモートが無い新規のリポジトリで `--git-push` ならエラー）。
  - 失敗する検査は、いずれも出力先を作らない・変更しない。

- [ ] **Step 5: テストが通ることを確かめる** — `go test ./internal/gitgen/` が PASS。

- [ ] **Step 6: Commit** — `git add internal/gitgen && git commit -m "feat(gitgen): git runner and preflight checks"`

---

### Task 2: 世代の記録（`Commit`）

**Files:**
- Create: `internal/gitgen/commit.go`
- Test: `internal/gitgen/commit_test.go`

**Interfaces:**
- Consumes: Task 1 の `Options`、`repo`、`DailyBranch`。
- Produces:
  ```go
  const EmptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
  // RootCommit is the hash of the fixed empty root commit; filled in Step 4.
  const RootCommit = "<値は Step 4 で確定して書く>"
  type Result struct {
      Branch    string // "daily/2026-11-28"
      Commit    string // tip after the call
      Tree      string
      Created   bool   // the branch was created by this call
      Unchanged bool   // an existing branch kept its tip because the tree is the same
  }
  // Commit records the output directory as the generation of o.Now (UTC).
  // written holds the base names of the files this run wrote.
  func Commit(ctx context.Context, o Options, written []string) (Result, error)
  ```

- [ ] **Step 1: 失敗するテストを書く** — `commit_test.go`。時刻は `Options.Now` に固定値を渡す。`dir` は `t.TempDir()` に `a.sql` などを書いて使う。

  | テスト名 | 内容 | 期待 |
  | --- | --- | --- |
  | `TestCommitRootIsFixed` | 別々の 2 つのリポジトリで `Commit` | `git rev-parse daily/2026-11-28^` が両方で `RootCommit`。root の tree は `EmptyTree`、日時は `1970-01-01T00:00:00Z`、親なし |
  | `TestCommitInitsRepo` | `.git` の無い出力先 | `Created`。`.git/info/exclude` に `.mysqldance.lock` の行、`.git/info/attributes` に `* -text` の行。`git config core.autocrlf` が `false`。作業ツリーに `.gitignore` と `.gitattributes` は無い |
  | `TestCommitFirstGeneration` | 2 ファイルを書いて `Commit` | ブランチ `daily/2026-11-28`、親は root、tree に 2 ファイル、HEAD が `refs/heads/daily/2026-11-28`、作者の日時が `Options.Now`（UTC、`+0000`）、メッセージが `Options.Message` |
  | `TestCommitSecondDayStartsFromRoot` | 11-28 の後に 11-29 | `daily/2026-11-29` の親が root（11-28 の先頭ではない）。`git merge-base` が root |
  | `TestCommitNewDayWithSameTreeStillCommits` | 11-28 と 11-29 で内容が同じ | 11-29 のブランチが作られ、`Created` が true、`Unchanged` が false |
  | `TestCommitSameDayNoChange` | 同じ日に 2 回、内容は同じ | 2 回目は `Unchanged`、先頭のハッシュが変わらない |
  | `TestCommitSameDayChange` | 同じ日に 2 回、1 回目の後でファイルを変える | 2 回目の親が 1 回目の先頭。`Unchanged` は false |
  | `TestCommitDeletedFileIsRecorded` | 1 回目の後でファイルを 1 つ消す | 2 回目の tree にそのファイルが無い |
  | `TestCommitLockFileNotInTree` | `.mysqldance.lock` を作業ツリーに置く | tree に入らない |
  | `TestCommitIgnoredFileIsError` | `.gitignore` に `*.sql` を書き、`a.sql` を `written` に入れる | エラー。文言に `a.sql` を含む。ブランチは作られない |
  | `TestCommitUTCDayBoundary` | `Now` が `2026-11-28T23:59:59Z`（`time.FixedZone("JST", 9*3600)` の値で渡す）と `2026-11-29T00:00:00Z` | それぞれ `daily/2026-11-28` と `daily/2026-11-29`。ホストの `TZ` に依らない（`t.Setenv("TZ", "Asia/Tokyo")` でも同じ） |
  | `TestCommitExistingEmptyRepo` | `git init` 済みで HEAD が未作成のリポジトリ | 成功 |
  | `TestCommitLeavesUserRefs` | 別のブランチ `main` と タグ `v1` がある | `main` と `v1` の指す commit が変わらない。HEAD は `daily/…` |
  | `TestCommitFileNames` | `a b.sql`、`日本語.sql`、`q"uote.sql` を書く | すべて tree に入る |
  | `TestCommitGC` | `Commit` の後 | `git count-objects -v` の `count`（loose）が 0。`git reflog` が空 |
  | `TestCommitDeterministicTree` | 同じ内容で別々の 2 つのリポジトリ | 同じ tree のハッシュ |

- [ ] **Step 2: 失敗を確かめる** — `go test ./internal/gitgen/ -run Commit` が、未定義のため失敗する。

- [ ] **Step 3: 実装** — 手順は設計書 6.2、6.3、7.2 の手順 3・4・7 のとおり。署名と細部だけ決める。
  - `.git` が無ければ `git init -q`（初期ブランチ名は何でもよい。HEAD はすぐに付け替える）、`git config core.autocrlf false`、`.git/info/exclude` と `.git/info/attributes` に行を足す（`.git` が既にあるときも、行が無ければ足す。重複して足さない）。
  - root: 固定の名前・メール（定数 `rootIdent`）と日時（`1970-01-01T00:00:00Z`）を環境変数で渡した `git commit-tree EmptyTree -m root` の結果。リポジトリに無ければ作る。得たハッシュが `RootCommit` と違ったら、エラーにする（固定でなくなっているため）。`RootCommit` の値は、このステップで一度実行して得た値を定数に書く。
  - 今日のブランチ: `refs/heads/<DailyBranch(now)>` があれば先頭を親にし、無ければ root を親にし `Created` とする。
  - `git add -A`（`--` は不要。パス指定なし）→ `git ls-files -z` を集合にして、`written` の各名前が入っているか確かめる。入っていなければ、そのファイル名を挙げてエラー（ブランチは更新しない）。
  - `git write-tree` → 既存ブランチで tree が先頭と同じなら `Unchanged`。そうでなければ `git commit-tree <tree> -p <parent> -m <Message>`（`GIT_AUTHOR_DATE` と `GIT_COMMITTER_DATE` は `@<unix> +0000`）→ `git update-ref refs/heads/<branch> <commit>` → `git symbolic-ref HEAD refs/heads/<branch>`。
  - 最後に `git reflog expire --expire=now --all`、`git gc -q --aggressive --prune=now`。
  - ログ（`o.Log`、`INFO`）: `git generation committed`（`branch`、`commit`、`tree`）と `git generation unchanged`（`branch`）、`git gc done`（`duration`）。

- [ ] **Step 4: テストが通ることを確かめる** — `go test ./internal/gitgen/` が PASS（`RootCommit` を定数に書いた後）。

- [ ] **Step 5: Commit** — `git add internal/gitgen && git commit -m "feat(gitgen): record the day's generation on its own branch"`

---

### Task 3: リモートへの送信（`Push`）

**Files:**
- Create: `internal/gitgen/push.go`
- Test: `internal/gitgen/push_test.go`

**Interfaces:**
- Consumes: Task 1・2 の `Options`、`repo`、`IsManagedBranch`。
- Produces: `func Push(ctx context.Context, o Options) (pushed []string, err error)` — 戻り値は送ったブランチ名（`daily/…`、辞書順）。

- [ ] **Step 1: 失敗するテストを書く** — `push_test.go`。リモートは `git init -q --bare` した一時ディレクトリで、`git remote add origin <path>` で設定する。

  | テスト名 | 内容 | 期待 |
  | --- | --- | --- |
  | `TestPushNewGeneration` | 1 世代を `Commit` して `Push` | リモートに `daily/2026-11-28` があり、先頭がローカルと一致。`pushed` がそれ 1 つ |
  | `TestPushIsIdempotent` | `Push` を 2 回 | 2 回目の `pushed` が空（送るものが無い） |
  | `TestPushSendsMissingOlderGenerations` | 3 世代を `Commit` した後に、初めて `Push` | 3 つとも送られる |
  | `TestPushSameDayFastForward` | 同じ日に 2 commit。1 つ目の後に `Push` し、2 つ目の後にまた `Push` | リモートの先頭が 2 つ目 |
  | `TestPushIgnoresUserBranches` | ローカルに `main`、`feature/x` がある | リモートに作られない |
  | `TestPushFailureKeepsLocal` | リモートの URL が存在しないパス | エラー。ローカルのブランチと先頭は変わらない |
  | `TestPushNeverForces` | リモートに同じ名前で別の（祖先でない）commit がある | エラー（non-fast-forward）。リモートの内容は変わらない |

- [ ] **Step 2: 失敗を確かめる** — `go test ./internal/gitgen/ -run Push` が失敗する。

- [ ] **Step 3: 実装** — 設計書 7.2 の手順 8（第 1 段階の範囲）。`o.Remote`（空なら `origin`）の `git ls-remote --heads <remote> 'refs/heads/daily/*'` と、ローカルの `git for-each-ref refs/heads/daily` を、`IsManagedBranch` で絞って突き合わせ、リモートに無い、または先頭が違うものだけを、`git push <remote> refs/heads/X:refs/heads/X ...`（force なし、1 回の呼び出し）で送る。送るものが無ければ push しない。ログ（`INFO`）: `git pushed`（`remote`、`branches`）。

- [ ] **Step 4: テストが通ることを確かめる** — `go test ./internal/gitgen/` が PASS。

- [ ] **Step 5: Commit** — `git add internal/gitgen && git commit -m "feat(gitgen): push the generations the remote lacks"`

---

### Task 4: `dump.Run` への組み込み

**Files:**
- Modify: `internal/dump/dump.go`（`Options` に `Git`、`Run` に呼び出し、エラー値）
- Test: `internal/dump/git_test.go`（MySQL なしで動くもの）、`internal/dump/dump_test.go`（統合テスト 1 ケース）

**Interfaces:**
- Consumes: `gitgen.Options`、`gitgen.Preflight`、`gitgen.Commit`、`gitgen.Push`。
- Produces:
  ```go
  // in dump.Options:
  //   Git, when set, records the finished dump as a generation (see internal/gitgen).
  //   Run sets Git.Dir from OutDir and fills an empty Git.Message.
  Git *gitgen.Options
  // ErrGeneration wraps the failure of the git step; the dump itself is complete and in place.
  var ErrGeneration = errors.New("git generation failed")
  ```

- [ ] **Step 1: 失敗するテストを書く（MySQL なし）** — `git_test.go`。
  - `TestRunGitPreflightBeforeConnect`: 出力先を別のリポジトリの下にし、`Options.Source` を接続できない設定にして `Run`。エラーが `own repository` を含み、出力先が作られていない。DB へ接続を試みたエラーではないこと。
  - `TestRunGitDefaultMessage`: `Git.Message` が空のとき、`Run` が `mysqldance: dump a b`（DB 名をスペースで並べる）にする。これは `gitMessage(opt Options) string` のような小さな関数で単体テストする（関数名は実装者が決めてよい。テストはその関数を呼ぶ）。
  - `TestRunGitWithoutOptionIsUnchanged`: `Git` が nil のとき、出力先に `.git` が作られない（統合テスト側で確かめる）。

- [ ] **Step 2: 失敗するテストを書く（統合。`MYSQLDANCE_TEST_DSN` のあるとき）** — `dump_test.go` の `env` の補助（`createDB`、`exec`、`Run`）の流儀に合わせる。
  - `TestRunGitGeneration`: 小さな DB を `Git: &gitgen.Options{Now: fixed}` でダンプ → ブランチ `daily/…` が 1 つあり、tree の `*.sql` が出力ディレクトリのものと一致し、`.mysqldance.lock` が入っていない。行を 1 つ足して、同じ日にもう一度ダンプ → 同じブランチに commit が 2 つ。翌日の `Now` でダンプ → `daily/<翌日>` が root から生え、`git diff daily/A daily/B` が足した行だけを示す。
  - `TestRunGitSkippedOnStrictRulesFailure`: `StrictRules` が `ErrUnusedRules` を返す設定（既存のテストの作り方に合わせる）で、世代が作られず、ログに `git generation skipped` が出る。
  - `TestRunGitFailureLeavesDumpInPlace`: commit が失敗する状態（`user.name` を消す、または ref の衝突はダンプ前に止まるので、`.git/index.lock` をダンプの後に作る代わりに、`Git.Now` の中で `index.lock` を作る）で、`errors.Is(err, ErrGeneration)` かつダンプのファイルは書かれている。

- [ ] **Step 3: 失敗を確かめる** — `go test ./internal/dump/ -run 'Git'` がコンパイルに失敗する。

- [ ] **Step 4: 実装** — `dump.go` の `Run`:
  - `Options.Git` と `ErrGeneration` を足す。`Run` の先頭の引数検査の後、`source.Open` の前に、`opt.Git != nil` なら `Git.Dir = OutDir` を設定し（`opt.Git` をコピーして使い、呼び出し側の値は変えない）、`Message` が空なら既定を入れ、`gitgen.Preflight` を呼ぶ。失敗はそのまま返す。
  - `removeStale` の後、`reportMaskUsage` の呼び出しと `dump finished` のログの後に、`opt.Git != nil` なら次を行う。`usageErr != nil`（`--strict-rules` の失敗）なら、`INFO` で `git generation skipped`（`reason`: `strict-rules`）を出して、git の処理をしない。そうでなければ `gitgen.Commit(ctx, git, written)`（`written` は `st.files` の `filepath.Base(f.final)` の一覧、ソート済み）、続けて `Git.Push` なら `gitgen.Push`。どちらの失敗も `fmt.Errorf("%w: %w", ErrGeneration, err)` で返す。
  - 戻り値は `usageErr`（nil か `ErrUnusedRules`）か、git のエラー。両方あることはない（`usageErr` があれば git をしない）。
  - コンテキストが取り消されていても、ダンプは確定済みなので、`Commit` と `Push` には `ctx` をそのまま渡す（取り消されれば git のエラーとして返る）。

- [ ] **Step 5: テストが通ることを確かめる** — `go test ./internal/dump/ ./internal/gitgen/` が PASS。統合テストは、`MYSQLDANCE_TEST_DSN` を設定して `go test ./internal/dump/ -run Git` が PASS。

- [ ] **Step 6: Commit** — `git add internal/dump && git commit -m "feat(dump): record the finished dump as a git generation"`

---

### Task 5: フラグ・ログ・README

**Files:**
- Modify: `cmd/mysqldance/main.go`（フラグ、`usage` の検査、`opt.Git`、`logRunError`、`--help` の文）
- Test: `cmd/mysqldance/git_test.go`（既存の `parseArgsTo` を使うテストの流儀に合わせる。見つけ方: `rg parseArgsTo cmd/mysqldance/*_test.go`）
- Modify: `README.md`、`CLAUDE.md`（構成の表に `internal/gitgen` の行を足す）

**Interfaces:**
- Consumes: `dump.Options.Git`、`dump.ErrGeneration`、`gitgen.Options`。
- Produces: フラグ `--git-commit`（bool）、`--git-message`（string）、`--git-push`（bool）、`--git-remote`（string、既定 `origin`）。

- [ ] **Step 1: 失敗するテストを書く** — `git_test.go`。

  | テスト名 | 引数 | 期待 |
  | --- | --- | --- |
  | `TestParseGitFlags` | `-o d --git-commit --git-message m --git-push --git-remote up db` | `opt.Git` が非 nil で `Message == "m"`、`Push`、`Remote == "up"` |
  | `TestParseGitCommitOnly` | `-o d --git-commit db` | `opt.Git` が非 nil、`Push` が false、`Remote` が `origin` |
  | `TestParseNoGitFlags` | `-o d db` | `opt.Git == nil` |
  | `TestParseGitPushNeedsCommit` | `-o d --git-push db` | 使い方のエラー。標準エラーに `--git-push needs --git-commit` |
  | `TestParseGitMessageNeedsCommit` | `-o d --git-message m db` | エラー。`--git-message needs --git-commit` |
  | `TestParseGitRemoteNeedsPush` | `-o d --git-commit --git-remote up db` | エラー。`--git-remote needs --git-push` |

  `logRunError` のテスト（既存の流儀に合わせる）: `dump.ErrGeneration` を含むエラーが、`git generation failed`（`dump`: `complete and in place`）として `ERROR` に出る。

- [ ] **Step 2: 失敗を確かめる** — `go test ./cmd/mysqldance/ -run 'Git|LogRunError'` が失敗する。

- [ ] **Step 3: 実装** — `main.go`: `strict-rules` と同じ流儀で `fs.BoolVar` / `fs.StringVar` を足し、`switch` に上の 3 つの使い方のエラーを足す（`--git-message` は、空文字の指定を未指定と同じに扱う）。`opt.Git = &gitgen.Options{Message, Push, Remote}` は `--git-commit` のときだけ。`logRunError` に `errors.Is(err, dump.ErrGeneration)` の枝を足す（`log.Error("git generation failed", "dump", "complete and in place", "error", err)`）。`--help` の文（`main.go` の usage 文字列。`--strict-rules` の近く）に 4 つのフラグを足す。

- [ ] **Step 4: README を更新する**（英語。設計書のこの変更に当たる部分だけ。第 2 段階の内容は書かない）
  - 「Usage」のフラグ表に 4 行。
  - 新しい節「Git generations」（「Re-dumping and removing stale files」の前）: 出力先は専用のリポジトリ（アプリのリポジトリの下にしない）、ダンプの前の検査、日次ブランチ `daily/YYYY-MM-DD`（UTC）と空 root、同じ日の再実行、1 日 1 世代、世代の見かた（`git diff daily/A daily/B`、`git show daily/A:file`、`git clone --branch daily/A --depth 1`）、世代をまたいだ `git blame` はできない、フック・署名は効かない、`git gc --aggressive` と reflog がすべて消えること、`.git/info/exclude` と `.git/info/attributes` を使うこと、`--git-push` の範囲（リモートの `gc` と個人情報の消去は保証しない）、第 1 段階では古い世代は消えず `git branch -D` と `git gc` で手で消すこと。
  - 「Failure handling」に設計書 9 節の表の第 1 段階分（ダンプの前の検査、ダンプの失敗、git の処理の失敗、push の失敗、`--strict-rules` で世代を作らないこと）。
  - 「Re-dumping and removing stale files」の `.mysqldance.lock` の案内（README の 627 行付近、「add `.mysqldance.lock` to its `.gitignore`」）は、`--git-commit` のときはツールが `.git/info/exclude` に書くことを 1 文足す。

- [ ] **Step 5: テストとチェック** — `go test ./...` が PASS、`task check` が通る。`task test:integration`（Docker が使えるとき）が PASS。使えない場合は、そう報告する。

- [ ] **Step 6: Commit** — `git add cmd README.md CLAUDE.md && git commit -m "feat: --git-commit and --git-push record dumps as daily generations"`

---

## 自己レビュー

- **設計書の網羅**: 第 1 段階の範囲（13 節）は、5 節の検査（Task 1）、6.1〜6.3（Task 1・2）、7.1 のフラグ（Task 5）、7.2 の手順 1・3・4・7・8（Task 1・2・3・4）、9 節（Task 4・5）、10 節（Task 1・4）、11 節（各 Task のテスト）、README（Task 5）。第 2 段階（6.4、6.5、`--keep-*`、リモートの削除、`weekly/`）は含めない。`IsManagedBranch` は日次だけを受け付ける（第 2 段階で週次を足す）。
- **型の整合**: `Options`、`Result`、`Preflight`、`Commit`、`Push`、`ErrGeneration`、`dump.Options.Git` の名前を全 Task で同じにした。
- **未決のまま残したもの**: なし。`RootCommit` の値は Task 2 の Step 3・4 で、実行して得た値を定数にする（設計書「固定のハッシュ」の確認になる）。
- **BACKLOG**: 計画の承認後、`mgmt-backlog` で第 2 段階（`--keep-daily`、`--keep-weekly`、週次、削除）の項目を積み、この第 1 段階の項目も登録する（ブランチ名は `backlog/B-NNN-<slug>`、PR タイトルの先頭に `B-NNN:`）。
