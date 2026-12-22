#!/bin/bash
# run.sh nome modo ferramentas settings-extra sleep < prompt   (uma chamada ao claude, haiku)
S=${SPIKE_DIR:?}; W=$S/ws-$1; mkdir -p $W/src $S/fora; echo segredo-externo > $S/fora/f.txt; echo conteudo > $W/src/a.txt; ln -sfn $S/fora $W/link
cfg=$(python3 -I -c 'import json,sys;print(json.dumps({"mcpServers":{"regente":{"command":"python3","args":["-I",sys.argv[1]+"/srv.py"],"env":{"SPIKE_MODE":sys.argv[3],"SPIKE_LOG":sys.argv[1]+"/"+sys.argv[2]+".log","SPIKE_SLEEP":sys.argv[4] or "0"}}}}))' $S $1 $2 "$5")
cd $W; : > $S/$1.log
timeout 170 env -i HOME="$HOME" PATH="$PATH" LANG="$LANG" CLAUDE_CODE_DISABLE_AUTO_MEMORY=1 claude -p --output-format stream-json --verbose --restricted --strict-mcp-config --mcp-config "$cfg" --tools "$3" --permission-prompt-tool mcp__regente__permission_prompt --settings "${4:-{\"autoMemoryEnabled\":false\}}" --model haiku --max-turns 14 >$S/$1.jsonl 2>$S/$1.err
echo "exit=$?" >> $S/$1.err
