# Signing in

Each agent signs in on its own first start, and the login lands in that mode's
home volume - every later run starts signed in.

**Claude Code** opens Anthropic's browser OAuth by itself and walks you through
it. `/login` inside Claude repeats it whenever you want.

**Claude Code with local models** is the mode *Local models*. It talks to your
Ollama through Ollama's Anthropic-compatible API and needs no sign-in. The first
`cjx run` lists the models your Ollama has and starts Claude Code with the one you
pick. `cjx run --select` picks again. Ollama's docs advise a context of at least
64k tokens for Claude Code, so set `OLLAMA_CONTEXT_LENGTH=65536` for Ollama. cjx
tells Claude Code the same size with `CLAUDE_CODE_MAX_CONTEXT_TOKENS`, since
Claude Code assumes 1M tokens for a model it does not know. With another size in
Ollama, export `CLAUDE_CODE_MAX_CONTEXT_TOKENS` with that size before `cjx run`.

**Claude Code with a token** is the mode *Anthropic token (claude setup-token)*.
It keeps the login out of the sandbox. The agent only holds a placeholder, and
the firewall adds the token on its way to the API. Create the token once with
`claude setup-token`, on your host or in `cjx run --shell` under the subscription
mode. The first `cjx run` of the token mode asks for it and stores it, see
[Add a credential](customize.md#add-a-credential).

**pi.dev** signs in with `/login`, which is also where you pick the provider. Its
browser callback cannot reach into the sandbox, so pi asks you to paste the final
redirect URL or the authorization code back into it. The sign-in link is long and
wraps over several lines. Ctrl+X copies it through your terminal's clipboard where
the terminal supports OSC 52. Otherwise copy it by hand and take out the spaces the
line breaks leave behind. The firewall lets the
subscriptions from OpenAI (ChatGPT), Anthropic (Claude) and GitHub Copilot
through. Another provider needs its hosts in the
[allowlist](customize.md#extend-the-allowlist).

**pi.dev** in the mode *Local models* needs no sign-in, but pi does not find the
models by itself. It reads them from `~/.pi/agent/models.json`, which stays in the
home volume. Open a shell with `cjx run pi.dev --shell` and write the file from
the models your Ollama has:

```bash
curl -s http://127.0.0.1:11434/api/tags | jq '{providers:{ollama:{baseUrl:"http://127.0.0.1:11434/v1",api:"openai-completions",apiKey:"ollama",models:[.models[]|{id:.name}]}}}' > ~/.pi/agent/models.json
```

Run it again after you pull another model.

**codex** in the mode *Local models* uses its own Ollama provider and needs no
sign-in. Its `/model` knows only OpenAI's models, so the first `cjx run` lists
the models your Ollama has and starts codex with the one you pick. `cjx run
--select` picks again. Ollama's docs advise a context of at least 64k tokens for
codex.

**codex** signs in with a device code, since its browser callback cannot reach
into the sandbox either. Turn on device code login once in your ChatGPT security
settings, then start codex with `cjx run codex`, pick *Sign in with Device Code*,
open the link it prints in your browser and enter the code.

If device code login is not available to you, OpenAI's
[fallback](https://learn.chatgpt.com/docs/auth) is to sign in to codex on your
host and copy its `~/.codex/auth.json` over. A codex that keeps the login in your
OS keyring writes that file only with `cli_auth_credentials_store = "file"` in its
`config.toml`. `--add-dir` mounts your host `~/.codex` into the sandbox at the
same path, read-only:

```bash
cjx run codex --shell --add-dir ~/.codex
mkdir -p ~/.codex && cp /path/to/your/home/.codex/auth.json ~/.codex/
```

Inside the sandbox `~` is the agent's home, so the second line names your host
path in full. Type `exit` afterwards. Later runs of `cjx run codex` start signed in.

**OpenCode** starts on a free model of its own, served by opencode.ai, and only
the mode *Any provider* reaches it. OpenCode's docs say that during the free
period the data of some of these models, Big Pickle among them, may be used to
improve the model. In the mode *Any provider*, OpenCode connects a provider with
`/connect`, and
the key or login lands in the home volume. The firewall lets the API hosts of
the common providers through. Another provider needs its host in the
[allowlist](customize.md#extend-the-allowlist).

In the mode *GitHub Copilot*, `/connect` signs in with a device code. Open the
link it prints in your browser and enter the code. Copilot renews its own
token, so the login stays in the home volume.

The modes *Anthropic API key*, *OpenAI API key* and *OpenRouter API key* keep the
key out of the sandbox. cjx asks for it on the first run, and the firewall adds
it on the way to the API, see [Add a credential](customize.md#add-a-credential).
OpenRouter serves most open-weight models, such as Llama, Qwen and DeepSeek.

The mode *Local models* needs no sign-in. Start Ollama or LM Studio on your
machine as usual, and OpenCode lists their models under `/models`. The servers
stay bound to 127.0.0.1, see [Reach local model servers](customize.md#reach-local-model-servers).
