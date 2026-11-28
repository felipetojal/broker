#!/usr/bin/env python3
"""Wire the dashboard into an existing checkout, without replacing main.go."""
from pathlib import Path
import re
import shutil

root=Path(__file__).resolve().parent.parent
main=root/'main.go'
mod=root/'go.mod'
if not main.is_file() or not mod.is_file():
 raise SystemExit('Extraia este pacote na raiz do projeto, ao lado de main.go e go.mod.')
module=re.search(r'^module\s+(\S+)',mod.read_text(),re.M)
expected='github.com/gabrielamb2k/Multiplayer-market-trading'
if not module or module.group(1)!=expected:
 raise SystemExit('O módulo deste projeto difere do esperado; ajuste os imports de internal/marketview/http.go antes de integrar.')
s=main.read_text()
if 'engine.NewExchange' not in s or 'http.ListenAndServe' not in s:
 raise SystemExit('main.go tem estrutura diferente da versão compartilhada. Siga a integração manual no LEIA-ME_DASHBOARD.md.')
if 'marketview.Register(http.DefaultServeMux, ex, pool)' not in s:
 import_path='"'+expected+'/internal/marketview"'
 if import_path not in s:
  match=re.search(r'\bimport\s*\(',s)
  if not match:raise SystemExit('Bloco de imports não encontrado; siga a integração manual.')
  s=s[:match.end()]+'\n\t'+import_path+s[match.end():]
 anchor=re.search(r'(?m)^([ \t]*)(?:err\s*(?::=|=)\s*)?http\.ListenAndServe\(',s)
 if not anchor:raise SystemExit('Ponto de inicialização HTTP não encontrado; siga a integração manual.')
 indent=anchor.group(1)
 wiring=indent+'marketview.Register(http.DefaultServeMux, ex, pool)\n'
 if not re.search(r'http\.HandleFunc\(\s*"/dashboard"',s):
  wiring+=indent+'http.HandleFunc("/dashboard", func(w http.ResponseWriter, r *http.Request) {\n'+indent+'\thttp.ServeFile(w, r, "dashboard_bolsa.html")\n'+indent+'})\n'
 s=s[:anchor.start()]+wiring+s[anchor.start():]
changes={main:s}
docker=root/'Dockerfile'
if docker.exists():
 d=docker.read_text()
 if 'dashboard_bolsa.html' not in d:
  cmds=list(re.finditer(r'(?mi)^CMD\b',d))
  if not cmds:raise SystemExit('CMD não encontrado no Dockerfile; acrescente COPY dashboard_bolsa.html . na etapa final.')
  pos=cmds[-1].start();d=d[:pos]+'COPY dashboard_bolsa.html .\n'+d[pos:]
 changes[docker]=d
for path,content in changes.items():
 if path.read_text()==content:continue
 backup=path.with_name(path.name+'.dashboard.bak')
 if not backup.exists():shutil.copy2(path,backup)
 path.write_text(content)
 print('Atualizado:',path.name)
print('Integração pronta. Execute gofmt, testes e reconstrua motor_p. Consulte LEIA-ME_DASHBOARD.md.')
