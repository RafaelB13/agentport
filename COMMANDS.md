# Referência de comandos

Esta é a referência da interface de linha de comando do agentport. Nos
exemplos, `m2` é o nome de um perfil local e `devbox` é um destino aceito
pelo SSH (host, alias de `~/.ssh/config` ou `usuario@host`).

## Fluxo recomendado

```bash
agentport setup devbox --profile m2
agentport companion open m2
ssh devbox
codex
```

`setup` cria o perfil, configura os harnesses suportados que já existirem no
servidor e inicia o Companion. Depois disso, use o SSH normalmente e peça ao
agente para verificar o status com `agentport_status`.

## Comandos do usuário

### `setup`

```text
agentport setup <ssh-destination> [--profile NAME]
  [--agent all|codex|claude|gemini|agy|opencode|pi]
  [--version vX.Y.Z] [--remote-port 39123]
  [--skip-agent] [--skip-install] [--no-start]
```

É a forma recomendada de configurar um servidor. Instala a release compatível
no servidor Linux/macOS via SSH, cria ou substitui o perfil local, detecta e
configura os harnesses já instalados e, por padrão, inicia o Companion local.

- `--profile`: nome local do pareamento. Sem ele, o nome é derivado do destino.
- `--agent`: limita a configuração a um harness; `all` é o padrão.
- `--version`: escolhe a versão de release a instalar remotamente.
- `--remote-port`: porta loopback do servidor reservada ao túnel reverso. O padrão `39123` é substituído automaticamente por uma porta livre quando estiver ocupada no servidor (por exemplo, por outro túnel); se a porta for informada explicitamente e estiver ocupada, o comando falha. O Companion também troca a porta sozinho se o servidor recusar o túnel por porta ocupada.
- `--skip-agent`: não registra a integração MCP no servidor.
- `--skip-install`: não instala ou atualiza o binário remoto.
- `--no-start`: conclui a configuração sem iniciar o Companion.

Antes das etapas remotas, `setup` testa uma autenticação SSH por chave sem
interação. Se ela funcionar, preserva a configuração existente. Se o destino
aceitar somente senha, gera uma chave Ed25519 privada do agentport, pede a
senha uma vez para adicioná-la ao `authorized_keys` remoto e usa essa chave nos
túneis seguintes. A chave local fica em `os.UserConfigDir()/agentport/keys/`
com permissões privadas; `pair` não executa esse bootstrap.

Executar `setup` outra vez para o mesmo perfil gera um novo token de
pareamento e para o Companion anterior, caso esteja em execução.

### `pair`

```text
agentport pair <profile> <ssh-destination>
  [--agent all|codex|claude|gemini|agy|opencode|pi]
  [--remote-port 39123] [--skip-agent]
```

Cria somente o pareamento local e configura o harness remoto. É útil para
desenvolvimento ou quando o `agentport` já foi instalado manualmente no
servidor. Diferentemente de `setup`, não instala o binário remoto e não inicia
o Companion; faça isso com `agentport companion start <profile>`.

### `connect`

```text
agentport connect <profile>
  [--agent all|codex|claude|gemini|agy|opencode|pi]
```

Lê um perfil existente e (re)configura a integração agentport nos harnesses
remotos. Não reinicia o Companion nem altera o token ou a porta do perfil.

### `uninstall` e `disconnect`

```text
agentport uninstall <profile> --agent <codex|claude|gemini|agy|opencode|pi>
agentport disconnect <profile> --agent <codex|claude|gemini|agy|opencode|pi>
```

Remove somente a entrada MCP ou extensão do agentport do harness indicado no
servidor. `disconnect` é um alias de compatibilidade. Nenhum dos dois remove o
CLI do harness, o binário remoto, o perfil local ou o Companion em execução.

### `companion`

```text
agentport companion <start|stop|status|open|view|run> <profile>
agentport companion autostart <enable|disable|status> <profile>
```

Gerencia a parte local persistente do agentport.

- `start`: inicia o Companion em background. Ele mantém o bridge local e abre
  o túnel SSH reverso.
- `stop`: pede uma parada limpa do Companion e encerra o túnel. Se o Companion
  não parar em 8 s, ele é encerrado à força (mais 3 s de espera). A saída diz
  "parado" ou "não parou a tempo e foi encerrado à força". O bridge é encerrado
  junto quando nenhum outro Companion está rodando.
- `status`: imprime em JSON o perfil, o destino, o estado do túnel e o aviso de
  versão.
- `open` ou `view`: abre a página web local do Companion no navegador padrão.
- `run`: executa o Companion em primeiro plano; use para diagnóstico. `start`
  é preferível no uso normal.
- `autostart enable`: faz o Companion do perfil subir quando você entra na
  sessão, com o que cada sistema já tem: um LaunchAgent em
  `~/Library/LaunchAgents` no macOS, uma unidade de usuário do systemd em
  `~/.config/systemd/user` no Linux e uma tarefa `ONLOGON` do Agendador de
  Tarefas no Windows. O serviço executa `agentport companion serve <perfil>` e
  reinicia o processo se ele falhar. Ativar de novo recarrega a definição, e o
  perfil precisa existir. O serviço não abre um segundo Companion se já houver
  um rodando para o perfil.
- `autostart disable`: para o serviço e remove os arquivos que o `enable`
  criou. O Companion que o serviço iniciou é parado; um que você iniciou por
  conta própria continua rodando. Pode ser repetido sem erro, mas se o sistema
  se recusar a desligar o serviço o comando falha em vez de dizer que deu certo.
- `autostart status`: diz se o perfil sobe no login. No Linux e no Windows a
  resposta vem do próprio sistema (`systemctl is-enabled`, Agendador de
  Tarefas); no macOS, do LaunchAgent existir em `~/Library/LaunchAgents`, que
  é o que o faz carregar no login.

Um serviço de login não herda o seu terminal. Se o perfil está em um diretório
dado por `AGENTPORT_CONFIG_DIR`, o `enable` grava essa variável na definição do
serviço (LaunchAgent e systemd); no Windows, onde a tarefa não carrega variáveis,
o `enable` recusa e explica. O diretório de logs do macOS é criado no `enable`,
porque o launchd abre os arquivos de log antes de iniciar o processo.

### `upgrade`

```text
agentport upgrade
```

Baixa a release estável mais recente para a plataforma local, confere o
SHA-256 publicado em `checksums.txt` e o atestado de build do GitHub (a partir
da `v0.1.0`; `AGENTPORT_SKIP_ATTESTATION=1` ignora essa checagem) e
substitui o executável que está em uso.
Também atualiza todos os destinos dos perfis salvos, usando a identidade SSH
gerenciada pelo perfil quando houver. Para cada servidor, esta máquina baixa e
verifica o binário da plataforma dele (`uname`) e o envia por SSH; nenhum
instalador é baixado para o servidor, e uma versão igual ou mais nova que já
esteja lá não é substituída. Uma falha em um servidor não impede as
tentativas nos demais nem a atualização local; o resumo final identifica cada
perfil que falhou.

A ordem é: baixar e verificar o binário desta máquina (a etapa mais lenta, que a
saída anuncia), atualizar cada servidor, e só então parar os Companions em
execução, trocar o executável local e reiniciar esses Companions. A troca local
fica por último porque é a única parte difícil de desfazer: se algo falhar antes
dela, esta máquina fica como estava, e os túneis seguem no ar durante o trabalho
nos servidores.

Se esta máquina já está na release mais recente, nada é baixado, trocado ou
reiniciado aqui: o comando só atualiza os servidores que ainda estiverem
atrás, e o resumo distingue `updated` de `already up to date`.

Antes da troca local, o comando registra e para os Companions saudáveis. Após
a troca, reinicia somente esses perfis; um Companion que já estava parado
permanece parado. Em Windows, a troca é concluída por um pequeno processo
PowerShell depois que o comando termina, porque o `.exe` em execução fica
bloqueado pelo sistema.

Se o agentport foi instalado com o Homebrew, o comando não substitui o
executável, porque o keg pertence ao Homebrew. Ele detecta a instalação pelo
caminho real do executável (com os links simbólicos resolvidos): um caminho dentro
de `Cellar/agentport/`, ou dentro de `HOMEBREW_PREFIX/Cellar/agentport/`. Nesse
caso imprime `agentport foi instalado com o Homebrew. Execute: brew upgrade agentport`, e então atualiza os servidores salvos para a versão deste binário,
como faz em qualquer instalação. Para avançar o executável, use `brew upgrade agentport`; o próximo `agentport upgrade` atualiza os servidores para essa versão.
Se a detecção falhar, o comando segue o caminho normal. Um executável de build de
desenvolvimento (que não é uma release) não atualiza servidores; o comando só
imprime a instrução.

### Página web do Companion

`agentport companion open m2` abre uma página local protegida por uma URL com
token de visualização. Ela não é publicada na rede: o servidor HTTP escuta em
`127.0.0.1`. Não compartilhe essa URL.

A página aparece em inglês por padrão. Para vê-la em português, abra o endereço
com `?lang=pt-BR`, deixe o navegador preferir `pt-BR` ou inicie o Companion com
`AGENTPORT_LANG=pt-BR` (veja [Idioma](#idioma)). Os nomes dos botões abaixo estão
como aparecem em português; o original em inglês vem entre parênteses na
primeira menção.

A página atualiza a cada dois segundos e mostra:

- perfil e destino SSH;
- estado do túnel (`Conectado` ou `Desconectado`; em inglês, `Connected` ou
  `Disconnected`) e o último erro, quando há;
- aviso de release estável nova, com a versão e `agentport upgrade`;
- botão **Parar Companion** (*Stop Companion*), equivalente ao comando `companion stop`.

Ela é uma visão operacional: não transfere arquivos ao servidor.

**Logs e reinício.** Nos detalhes de uma porta, no menu da linha e na busca, o
painel oferece **Logs** (as últimas 200 linhas, com **Acompanhar** para
transmitir as novas, copiar, baixar em .txt e quebrar linhas) e, quando cabe,
**Reiniciar container** ou **Reiniciar serviço**. Os dois rodam
[`agentport svc`](#svc) no servidor pela conexão SSH do túnel (o ControlMaster),
e a API do painel só aceita o número da porta, um pid e o id hexadecimal de um
container. Se o agentport do servidor não tiver `svc`, o painel pede
`agentport upgrade`.

### `doctor`

```text
agentport doctor
```

Verifica se há um bridge local saudável e informa endereço e PID, além da porta
do proxy dos [endereços nomeados](#endereços-nomeados) (ou por que ele não está
rodando). Para o fluxo com Companion, prefira `agentport companion status <perfil>`,
que também inclui o estado do túnel e o campo `named`.

### `logs`

```text
agentport logs <profile>
agentport logs <profile> --export caminho/agentport.log
```

Mostra o caminho do log privado do Companion ou exporta uma cópia completa
para o caminho informado. Para coletar detalhes adicionais durante a
reprodução de um problema, reinicie o perfil com:

```text
agentport companion stop <profile>
agentport companion start <profile> --verbose
```

O modo verbose registra eventos do túnel SSH, além de mensagens
de erro. Ele não registra tokens nem conteúdo.

O Companion consulta a release estável no início e no máximo uma vez a cada 24
horas, compartilhando um cache privado entre perfis. O status também está na
ferramenta MCP `agentport_status`, que recomenda `agentport upgrade` quando há uma versão
nova.

### `help`

```text
agentport help
agentport help <command>
agentport <command> --help
```

Sem argumentos, `agentport` (ou `help`, `-h`, `--help`) lista todos os comandos
agrupados, cada um com uma linha de resumo. `agentport help <comando>` (ou
`agentport <comando> --help`) mostra a sintaxe e explica o comando e suas
opções, incluindo os aliases. Pedir ajuda nunca executa o comando. Um comando
desconhecido diz isso, aponta para `help` e sai com o código 2.

### `version`

```text
agentport version
agentport --version
agentport -v
```

Exibe a versão do binário. Os instaladores usam esse comando para decidir se
uma atualização é necessária.

## Diretórios

Os perfis e as chaves ficam sob o diretório de configuração. O estado de
execução (bridge, Companions, portas, sockets ControlMaster, logs e cache de
releases) fica sob o diretório de cache. As variáveis abaixo mudam esses
diretórios; caminhos relativos são recusados.

| Variável | Efeito |
| --- | --- |
| `AGENTPORT_CONFIG_DIR` | Base da configuração: `agentport/profiles` e `agentport/keys` ficam dentro dela. Padrão: `os.UserConfigDir()`. |
| `AGENTPORT_CACHE_DIR` | Base do cache: `agentport/bridge.json`, `companions/`, `ports/`, `logs/`, `release.json` e `cm/`. Padrão: `XDG_CACHE_HOME` quando definida (em qualquer sistema), senão `os.UserCacheDir()`. |

Os sockets ControlMaster têm limite de tamanho no Unix. Quando o caminho em
`agentport/cm/` ficaria longo demais, o socket vai para `/tmp/agentport-<uid>/`
(diretório `0700`).

## Idioma

A saída da linha de comando, o `help`, as mensagens dos instaladores e a página
web do Companion usam o idioma escolhido pelo ambiente, nesta ordem:

1. `AGENTPORT_LANG`
2. `LC_ALL`
3. `LC_MESSAGES`
4. `LANG`

A primeira variável definida decide, como na biblioteca C. Valores que começam
com `pt` (`pt`, `pt_BR`, `pt_PT`, `pt_BR.UTF-8`) dão português (Brasil); `es` e
`es_*` dão espanhol; `zh_TW`, `zh_HK`, `zh_MO` e `zh-Hant` dão chinês tradicional
(繁體中文). `C`, `POSIX`, `zh_CN`, `zh-Hans` e qualquer outro valor dão inglês
(en-US), que é o idioma-fonte.

- **CLI e instaladores** (`install.sh`, `install.ps1`): a mesma ordem. Exemplo:
  `LANG=pt_BR.UTF-8 agentport help`, ou `AGENTPORT_LANG=en agentport help` para
  forçar o inglês em um sistema em português.
- **Página do Companion**: `?lang=pt-BR` no endereço, depois o idioma que o
  navegador prefere (`Accept-Language`), depois o idioma detectado pelo processo do
  Companion, e por fim inglês.

Hoje só o português (Brasil) tem catálogo. Espanhol e chinês tradicional são
escolhidos quando o ambiente pede, mas as mensagens continuam em inglês até que os
catálogos existam (planejado). As mensagens de erro técnicas ficam em inglês de
propósito, para poderem ser pesquisadas. O que faltar em um catálogo aparece em
inglês.

## Comandos de integração e internos

### `harness`

```text
agentport harness <install|remove> <agy|opencode|pi> --name NAME
  [--port PORT --token TOKEN]
```

Instala ou remove diretamente a configuração global de AGY, OpenCode ou Pi no
usuário atual. `install` requer `--port` e `--token`. Normalmente este comando
é chamado no servidor por `setup`, `pair`, `connect` e `uninstall`; use-o
manualmente apenas para depurar uma integração.

### `mcp`

```text
agentport mcp
```

Inicia o servidor MCP via `stdio`. Requer `AGENTPORT_BRIDGE_PORT` e
`AGENTPORT_SESSION_TOKEN`, que são configurados automaticamente pelos
adaptadores. Não é necessário executá-lo diretamente em um terminal.

### `bridge`

```text
agentport bridge
agentport bridge stop [--force]
```

`agentport bridge` é o processo interno que recebe a inicialização pelo `stdin`
e mantém o bridge HTTP local. É iniciado pelo Companion; não deve ser executado
manualmente.

`agentport bridge stop` para um bridge que ainda esteja rodando. Ele se recusa
enquanto algum Companion o usar; `--force` para mesmo assim.

### `svc`

```text
agentport svc logs (--port N | --container ID) [--tail N] [--follow [--since UNIX]] [--json]
agentport svc restart --port N (--container ID | --pid N) [--json]
agentport svc resolve --port N [--json]
```

Roda na máquina em que é executado: o painel o chama no servidor por SSH para
**Logs** e **Reiniciar**, e você também pode rodá-lo lá. A porta é resolvida
com a mesma varredura de `agentport ports`:

- container do Docker ou do Podman: `docker logs --tail N --timestamps <id>`
  (ou `podman`) e `docker restart <id>`;
- processo dentro de um serviço do systemd (lido de `/proc/<pid>/cgroup`, cgroup
  v1 e v2): `journalctl -u <unit> -n N --no-pager -o short-iso`, com `--user`
  para uma unit do seu usuário. Só units de usuário são reiniciadas
  (`systemctl --user restart`); para uma unit do sistema o comando imprime o
  `sudo systemctl restart <unit>` para você rodar;
- qualquer outro processo: sem logs e sem reinício. Arquivos de log nunca são
  adivinhados.

`--tail` vale 200 por padrão e no máximo 5000. `--follow` continua imprimindo
linhas novas (`docker logs --follow`, `journalctl --follow`) e, quando o `stdin`
é um pipe, como numa sessão SSH sem terminal, termina e mata o comando de log
quando o `stdin` acaba: é assim que fechar o painel encerra o comando no
servidor. `--since` (um horário unix, em segundos) começa a partir dele em vez
das últimas linhas.

`restart` exige `--port` e quem deve estar na porta (`--container ID` ou
`--pid N`): a porta é resolvida de novo e nada é feito se ela mudou de dono.
Os comandos são executados sem shell; ids de container precisam ser
hexadecimais (12 a 64 dígitos) e nomes de unit, nomes simples do systemd.

Com `--json`, a resposta é sempre um objeto JSON (`"v": 1`, `ok`, `reason`,
`lines`, `target`...), inclusive para uma linha de comando errada. Status de
saída: 1 quando um comando falhou, 2 para uma linha de comando errada, 3 quando
o serviço da porta não tem logs nem reinício por aqui. Um agentport anterior a
este comando responde `unknown command "svc"` com status 2, e é assim que o
Companion sabe que precisa de `agentport upgrade`.

## Após reinicializações

Os perfis persistem, mas por padrão o agentport não registra autostart no
sistema. Depois de reiniciar o host, inicie explicitamente o perfil desejado:

```bash
agentport companion start m2
```

Para dispensar isso, ative `agentport companion autostart enable m2`.

Se apenas o servidor remoto reiniciar, um Companion que permaneça vivo no host
tentará restabelecer automaticamente o mesmo túnel, com espera progressiva de
1 a 30 segundos.

## Portas do servidor

O agente pede portas pelas ferramentas MCP `ports_forward`, `ports_unforward`,
`ports_list` e `forwards_list`. Cada pedido aparece no Companion como um pedido
pendente, e só o que você aprovar vira uma porta local. Os comandos abaixo são
a mesma decisão feita pelo terminal, sem o painel.

```text
agentport ports [perfil] [--json] [--all]
agentport requests [--profile NOME]
agentport approve <request-id> (--all | --port N) [--local N] [--duration session|1h|pin] [--profile NOME]
agentport deny <request-id> [--profile NOME]
agentport forwards [--profile NOME] [--json]
agentport forward <porta-remota>[:<porta-local>] [mais portas...] [--profile NOME] [--label TEXTO] [--path /x] [--duration session|1h|pin] [--open] [--json]
agentport unforward <porta...> [--profile NOME]
agentport unforward --all [--profile NOME]
agentport hosts
agentport preset list [--profile NOME] [--json]
agentport preset open|close|delete <nome> [--profile NOME] [--json]
agentport preset save <nome> <porta-remota>[:<porta-local>]... [--duration session|1h|pin] [--profile NOME] [--json]
agentport preset save <nome> --from-group <grupo> [--duration session|1h|pin] [--profile NOME] [--json]
```

- `ports` sem perfil lista as portas da máquina em que roda (o servidor, quando
  executado lá). Com perfil, roda a listagem no servidor por SSH e marca as
  portas que este Companion já encaminha.
- A coluna `NAME` (e `display_name` no `--json`) diz o que roda na porta: o
  serviço do compose (`db (shop)`) ou o container, quando a porta é publicada
  pelo Docker ou pelo Podman (consultados pelo socket local ou pela CLI, com
  1,5 s de limite); senão o projeto da pasta de trabalho e o framework da linha
  de comando (`site · Next.js`); senão o nome do processo. Sem Docker, sem
  permissão no socket ou com o daemon lento, os campos do container ficam vazios.
- `cpu_percent` e `mem_bytes` no `--json` dizem quanto o dono da porta usa: o
  cgroup do container ou, senão, o processo que escuta (sem os filhos). A CPU é
  a fatia de um núcleo desde a execução anterior, que fica guardada em
  `usage-samples.json` na pasta de cache do agentport; a primeira execução só
  traz a memória. No macOS a memória e a CPU vêm do `ps`; containers do Docker
  Desktop rodam numa VM e ficam sem esses números.
- `approve --all` aprova todas as portas do pedido; `--port N` aprova só essa e
  pula as demais. Se a porta local estiver ocupada, outra livre é usada e o
  resultado diz qual.
- `--duration session` (padrão) vale enquanto a sessão do agente durar; `1h` fecha
  sozinho depois de uma hora; `pin` fica aberta até você fechar.
- `forward` abre portas do servidor sem agente nem pedido, como **Abrir porta**
  no painel: o forward é seu (origem `manual`, selo **Você** no painel).
  `5173:3000` abre a porta 5173 do servidor na porta local 3000; sem porta local,
  usa o mesmo número e, se ela estiver ocupada, outra livre, dizendo qual. Imprime
  a URL de cada porta (e o endereço `*.localhost`, quando o Companion der um).
  `--label` e `--path` dão nome e caminho à porta, `--duration` funciona como em
  `approve`, `--open` abre a URL no navegador e `--json` imprime JSON. Exemplo:
  `agentport forward 5173 --profile m2`.
- `unforward` fecha a porta mesmo que outro agente ou o painel a use. Um agente
  só solta o próprio uso dela (`ports_unforward`).
- `forwards` mostra também a coluna `NAMED URL`, o endereço nomeado de cada porta
  (veja abaixo); `--json` traz `name`, `custom_name` e `named_url`.
- `hosts` imprime linhas opcionais do `/etc/hosts` para os endereços nomeados
  atuais. Ele nunca edita o arquivo.
- `preset` guarda grupos de portas com nome (presets), por perfil, em
  `ports/<perfil>.presets.json` na pasta de cache do agentport (modo 0600,
  gravado de forma atômica). Um preset tem até 50 portas; o nome tem de 1 a 40
  letras, dígitos, espaços, `-`, `_` ou `.`, começando e terminando com letra ou
  dígito, e é único sem diferenciar maiúsculas. `save NOME 3002 5432:15432 6379`
  cria ou substitui o preset (`5432:15432` fixa a porta local; `--duration` vale
  para as portas que ele abrir); `save NOME --from-group GRUPO` salva as portas
  abertas nesse grupo. `open` abre cada porta como `forward`: as que já estão
  abertas são puladas (sem mudar nada nelas) e uma porta local ocupada recebe
  outra livre, dizendo qual. Os forwards abertos recebem o nome do preset como
  grupo (`group`). `close` fecha só os forwards desse grupo; `delete` apaga o
  preset e deixa as portas abertas. `list` mostra quantas portas de cada preset
  estão abertas no grupo dele (`open`, `partial` ou `closed`). O painel faz o
  mesmo pelos chips acima das portas abertas, por **Salvar como preset** no
  cabeçalho de um grupo ou numa seleção, e pelo grupo **Presets** da busca (⌘K).
  A API local é `GET/POST /v1/ports/presets`, `PUT/DELETE
  /v1/ports/presets/{nome}` e `POST /v1/ports/presets/{nome}/open|close`. Um
  arquivo de presets ilegível é movido para `.corrupt` e o Companion segue com a
  lista vazia.
- `forwards` mostra na coluna `HEALTH` (e em `health` no `--json`, como em
  `forwards_list`) se o serviço atrás da porta responde: `up`, `down` ou
  `unknown`, desde quando (`since`) e o último erro (`last_error`). O Companion
  verifica cada porta aberta a cada 10 s, mais ou menos (2 s de limite), mesmo
  com o painel fechado, e não verifica com o túnel caído. Uma mudança vale depois
  de duas verificações seguidas. Quando um serviço cai ou volta, ele mostra uma
  notificação do sistema (`osascript` no macOS, `notify-send` no Linux; no
  Windows, só a notificação do navegador, com o painel aberto), no máximo uma por
  porta por minuto, se as notificações do painel estiverem ligadas. O painel
  silencia uma porta com **Silenciar alertas** (*Mute alerts*), que fica salvo
  com a porta.

O Companion do perfil precisa estar rodando (`agentport companion start NOME`).
Sem ele, os comandos dizem como iniciá-lo.

### Endereços nomeados

Cada porta encaminhada ganha também um endereço nomeado, como
`http://site.m2.localhost:47080` em vez de `http://localhost:3025`. O painel usa
esse endereço no botão **Abrir** e na linha da URL; o endereço `localhost`
continua nos detalhes e no botão de copiar. As ferramentas MCP `ports_forward` e
`forwards_list` devolvem `name` e `named_url`, e o agente passa o `named_url`
para você.

**Como funciona.** O bridge local, um por máquina e compartilhado por todos os
perfis, roda um proxy reverso que escuta só em `127.0.0.1` e `::1`. Cada
Companion envia ao bridge a tabela dos seus forwards a cada mudança e a cada 15
segundos; o bridge descarta a tabela de um Companion que parou de enviá-la por
90 segundos. O proxy lê o `Host` e repassa a requisição para `127.0.0.1:<porta
local>` daquele forward, com streaming do corpo, server-sent events e upgrade
para WebSocket (hot reload do Vite e do Next.js).

- O endereço é `<nome>.<perfil>.localhost`. O nome vem do rótulo da porta, senão
  do processo no servidor, senão `p<porta>`; usa letras minúsculas, dígitos e
  hífens, com no máximo 63 caracteres. Nomes repetidos ganham `-2`, `-3` e ficam
  com eles até a porta fechar, inclusive depois de reiniciar o Companion. Um nome
  próprio se escolhe no diálogo **Editar** do painel.
- `<porta remota>.<perfil>.localhost` (por exemplo `3025.m2.localhost`) sempre
  funciona.
- O cabeçalho `Host` original é mantido, e o proxy define `X-Forwarded-Host`,
  `X-Forwarded-Proto` e `X-Forwarded-For`. A opção **Enviar Host como
  localhost:&lt;porta&gt;** troca o `Host` para servidores que só aceitam
  `localhost`.
- Um nome desconhecido responde 404 com a lista dos nomes do perfil; uma porta
  fechada responde 502 com uma página que diz isso.
- O proxy só responde a nomes `*.localhost` (proteção contra DNS rebinding),
  recusa URLs absolutas e `CONNECT`, limita os cabeçalhos a 32 KiB e nunca
  encaminha para o bridge nem para a API de controle de um Companion.

**Porta 80 ou porta alternativa.** O proxy tenta a porta 80, em que os endereços
dispensam a porta. Num endereço de loopback, a porta 80 exige privilégios de
administrador no Linux e no macOS (o macOS só libera portas baixas para bind em
todas as interfaces, que o agentport nunca usa). Por isso, na prática, o proxy
usa a porta alternativa, 47080 por padrão, e os endereços terminam em `:47080`.
Uma porta que outro programa já atende em loopback é pulada. A porta alternativa
se muda no diálogo **Endereços nomeados** do painel (botão do globo); ela fica em
`agentport/proxy.json`, no diretório de configuração, e vale para todos os
servidores da máquina. **Usar endereços nomeados** liga ou desliga o recurso por
perfil.

**Navegadores e resolução de nomes.** Chrome, Edge e Firefox resolvem qualquer
`*.localhost` para o loopback sozinhos. No macOS 26 o resolvedor do sistema
também resolve: `curl`, `getaddrinfo` e o carregamento de URLs da Apple (o mesmo
do Safari) chegam a `site.m2.localhost`. Para um programa que não resolva esses
nomes, `agentport hosts` imprime linhas como estas, que você pode adicionar ao
`/etc/hosts` por conta própria (exige `sudo`). O agentport nunca edita esse
arquivo:

```text
127.0.0.1	site.m2.localhost
::1	site.m2.localhost
```
