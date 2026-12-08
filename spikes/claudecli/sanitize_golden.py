#!/usr/bin/env python3
"""Sanitiza saídas brutas do stream-json (local-*.jsonl) para virarem golden files.

Uso: python3 -I spikes/claudecli/sanitize_golden.py <raiz-do-repo> <destino> local-*.jsonl
Remove: caminhos com o usuário, utilização de cota, validade da credencial,
socket local e nomes de conectores do claude.ai da conta.
"""
import json, os, re, sys

REPO = sys.argv[1]
HOME = os.path.expanduser("~")
USER = os.path.basename(HOME)
WORKDIR = os.path.join(REPO, "spikes/claudecli/workdir")
OUTDIR = os.path.join(REPO, "spikes/claudecli/out")

def scrub_str(s):
    s = s.replace(WORKDIR, "/workspace").replace(OUTDIR, "/spike-out")
    s = s.replace(HOME, "/home/user")
    s = s.replace("-home-" + USER + "-", "-home-user-")
    # nome de usuário quebrado entre deltas de streaming
    s = s.replace(USER, "user")
    # conectores do claude.ai da conta (nomes de serviços pessoais)
    s = re.sub(r"claude_ai_[A-Za-z]+(?:_[A-Z][A-Za-z]*)*__", "claude_ai_Connector__", s)
    s = re.sub(r"(?i)\b(gmail|google drive|google calendar|google_drive|google_calendar|figma|figjam|claude docs)\b", "Connector", s)
    s = re.sub(r"(?i)fig(ma|jam)", "connector", s)
    return s

def scrub(v, key=None):
    if isinstance(v, dict):
        out = {}
        for k, x in v.items():
            if k == "credential_expires_at" and x is not None:
                out[k] = "2000-01-01T00:00:00.000Z"
            elif k == "utilization":
                out[k] = 0.0
            elif k == "resetsAt":
                out[k] = 946684800
            elif k == "mcp_servers" and isinstance(x, list):
                out[k] = [dict(m, name="claude.ai Connector %d" % i) if m.get("source") == "claudeai" else scrub(m)
                          for i, m in enumerate(x, 1)]
            elif k == "messaging_socket_path" and x:
                out[k] = "/run/user/1000/cc-socks/0.sock"
            else:
                out[k] = scrub(x, k)
        return out
    if isinstance(v, list):
        return [scrub(x) for x in v]
    if isinstance(v, str):
        return scrub_str(v)
    return v

dst = sys.argv[2]
os.makedirs(dst, exist_ok=True)
for src in sys.argv[3:]:
    name = os.path.basename(src).removeprefix("local-")
    with open(src) as f, open(os.path.join(dst, name), "w") as g:
        for line in f:
            line = line.rstrip("\n")
            if not line:
                continue
            g.write(json.dumps(scrub(json.loads(line)), ensure_ascii=False, separators=(",", ":")) + "\n")
    print("ok", name)
