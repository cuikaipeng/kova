---
title: コーディングエージェント
description: Claude Code、Codex などのエージェントに、自分の横で作業を動かし、Kova に進捗を報告することを教えます。
---

# コーディングエージェント

Kova で動くエージェントは、あなたと同じように `kova` コマンドを使えます: 下のペインで開発サーバーを起動し、2 つ目のエージェントにレビューを任せ、テストを待ち、行き詰まったらあなたに知らせます。

<a id="install-the-skill"></a>

## スキルをインストールする

```sh
kova skill setup
```

これで 2 つのものがインストールされます:

- エージェントに CLI を教える **スキル**。Claude Code は `~/.claude/skills/kova` から、CodeBuddy Code は `~/.codebuddy/skills/kova` から、Codex、OpenCode などのエージェントは `~/.agents/skills/kova` から読み込みます。
- エージェントがセッションを始めるときに実行される **フック**。エージェントに、どの Kova セッションとペインにいるかを伝えるので、それを調べる手間が省けます。また、あなたが付けたセッション名を勝手に変えないようも伝えます。さらに、エージェント自身のセッションを Kova に伝えるので、再起動のあとなど kovad が再起動したとき、エージェントは[会話を再開](./sessions.md#kovad)します。

フックは、インストールされているエージェントごとに、それぞれが探す場所に置かれます:

| エージェント   | フックの場所                                          |
| -------------- | ----------------------------------------------------- |
| Claude Code    | `~/.claude/settings.json` の `SessionStart` フック    |
| CodeBuddy Code | `~/.codebuddy/settings.json` の `SessionStart` フック |
| Codex          | `~/.codex/hooks.json` の `SessionStart` フック        |
| Pi             | 拡張機能 `~/.pi/agent/extensions/kova.ts`             |
| OMP            | 拡張機能 `~/.omp/agent/extensions/kova.ts`            |
| PiG            | 拡張機能 `~/.pig/agent/extensions/kova.ts`            |
| OpenCode       | プラグイン `~/.config/opencode/plugins/kova`          |

`CLAUDE_CONFIG_DIR`、`CODEBUDDY_CONFIG_DIR`、`CODEX_HOME`、`PI_CODING_AGENT_DIR`、`PI_CONFIG_DIR`、`PIG_CODING_AGENT_DIR`、`PIG_HOME`、`XDG_CONFIG_HOME` でエージェントのファイルの場所が変わっている場合、Kova はそれに従い、各設定ファイルのほかの部分はそのままにします。

1 つのエージェントだけをセットアップするには、`--agent` に `claude`、`codebuddy`、`codex`、`pi`、`omp`、`pig`、`opencode`、`agents` のいずれかを渡します。セットアップは一度だけです: スキルは Kova 自身のコピーへのリンクで、Kova のアップデートに合わせて更新されます。Pi、OMP、PiG、OpenCode のプラグインも Kova が最新に保ちます。`kova skill status` で、各部分が最新かどうかがわかります。

```sh
kova skill status    # インストール済みのものと、それが最新かどうか
kova skill show      # スキルを出力
kova skill remove    # スキルとフックをアンインストール
```

フックが働くのはセットアップ後に始めたエージェントのセッションだけで、エージェントが先に確認を求めることもあります:

- **Claude Code** は、信頼したフォルダでのみフックを実行します。
- **Codex** は新しいフックの承認を求めます: `/hooks` で Kova のフックを承認してください。
- **OpenCode** は、バックグラウンドサービスの起動時にプラグインを読み込みます: 作業中のセッションがないときに、一度 `opencode service restart` を実行してください。

OpenCode はエージェントのコマンドをペインではなくバックグラウンドサービスで実行するので、`KOVA_SESSION` と `KOVA_PANE` がありません。代わりに Kova がエージェントにペインを伝え、エージェントはそれを対象として指定します。同じ理由で、OpenCode のエージェントからの `kova report` はそのペインに届きません。

Kova の外では、フックは何もしません。

## エージェントにできること

自分の横で何かを動かす:

```sh
kova split --down -- npm run dev
kova new -n review -- claude
```

それを操作して結果を読む:

```sh
kova prompt review "review the changes in src/auth"
kova wait tests --for idle,error --timeout 10m
kova read tests -n 60
```

自分の横でテストを実行して、失敗した内容を読む:

```sh
pane=$(kova split --down -- go test ./...)
kova wait "$pane" --exit || kova read "$pane" -n 80
```

状況をあなたに伝える:

```sh
kova report working "Migrating the database" --progress 40
kova report blocked "Approve the production deploy?"
kova report done "Deployed to staging"
```

`blocked` の報告でセッションは*待機中*になり、あなたに通知されます。エージェントがこれを使うのは、あなたなしでは続けられないときだけにしてください。

## リモート操作

**リモート操作** がオン（デフォルト、**設定 › エージェント**）なら、エージェントはアプリ自体も操作できます: `kova focus` でセッションを表示したり、`kova do` でメニューのアクションを実行したり、`kova browser` でブラウザペインを操作したりします。エージェントを自分のセッションだけにとどめるには、`remote-control = false` でオフにします。

## 環境変数

すべてのペインには次の変数があります:

| 変数           | 値                             |
| -------------- | ------------------------------ |
| `KOVA_SESSION` | ペインのセッションの ID        |
| `KOVA_PANE`    | ペインの ID                    |

スクリプトが Kova の中で動いているかどうかは、`$KOVA_PANE` で確認できます。
