# agentport

[English](README.md) | **Português (Brasil)** | [Español](README.es.md) | [繁體中文](README.zh-Hant.md)

O agentport permite que um agente de código rodando em um servidor SSH use as
portas da sua máquina, com a sua autorização. O agente pode ver o que está
escutando no servidor e pedir que uma porta seja aberta na sua máquina, pela
conexão SSH que você já tem. Você decide o que é aberto e quando é fechado.

> **Em andamento.** A base já funciona: o Companion, o túnel SSH reverso, o
> servidor MCP, o registro automático nos agentes, os instaladores, os releases
> verificáveis, as ferramentas de portas com a sua aprovação, o painel (grupos,
> fechar todos, a aba Detectadas e um terminal web para o servidor) e a
> recuperação dos forwards depois que o Companion reinicia. O host Windows é
> compilado no CI, mas ainda não foi executado em um Windows real. O início
> automático ao conectar e a validação ponta a ponta do `v0.1.0` ainda estão
> abertos.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/panel-dark.png">
  <img alt="Painel do agentport no tema claro: um pedido do agente para a porta 6006 aguardando aprovação, acima de quatro portas abertas agrupadas em web, mobile e sem grupo, uma delas aberta por você" src="docs/images/panel-light.png" width="100%">
</picture>

**Conteúdo**

- [Instalação](#instalação)
  - [Script de instalação](#script-de-instalação)
- [O que é](#o-que-é)
- [Como funciona](#como-funciona)
- [Requisitos](#requisitos)
- [Configurar um servidor](#configurar-um-servidor)
- [Início automático](#início-automático)
- [Uso no dia a dia](#uso-no-dia-a-dia)
- [Usar sem agente de IA](#usar-sem-agente-de-ia)
- [O painel](#o-painel)
- [Terminal](#terminal)
- [Ferramentas MCP](#ferramentas-mcp)
- [Várias sessões de agente](#várias-sessões-de-agente)
- [Portas ocupadas no host](#portas-ocupadas-no-host)
- [Modo standalone](#modo-standalone)
- [Idiomas](#idiomas)
- [Segurança](#segurança)
- [Atualização](#atualização)
- [Desinstalação](#desinstalação)
- [Solução de problemas](#solução-de-problemas)
- [Desenvolvimento](#desenvolvimento)
- [Créditos](#créditos)
- [Licença](#licença)

## Instalação

O host Windows é compilado no CI, mas ainda não foi executado em um Windows real.

### Script de instalação

No macOS ou no Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/RafaelB13/agentport/main/scripts/install.sh | sh
```

Para escolher uma versão ou um diretório:

```bash
curl -fsSL https://raw.githubusercontent.com/RafaelB13/agentport/main/scripts/install.sh | sh -s -- --version vX.Y.Z --install-dir "$HOME/.local/bin"
```

No Windows, no PowerShell:

```powershell
irm https://raw.githubusercontent.com/RafaelB13/agentport/main/scripts/install.ps1 | iex
```

Para passar uma versão, baixe o script e execute-o com `-Version`:

```powershell
.\install.ps1 -Version vX.Y.Z
```

Os scripts detectam a plataforma, consultam o release mais recente, verificam
o release (veja abaixo) e comparam com a versão instalada. Eles baixam somente
quando o release é mais novo, então executar de novo é seguro. Opções:

| Opção | Shell | PowerShell | Variável de ambiente |
| --- | --- | --- | --- |
| Versão | `--version vX.Y.Z` | `-Version vX.Y.Z` | `AGENTPORT_VERSION` |
| Diretório de instalação | `--install-dir CAMINHO` | `-InstallDir CAMINHO` | `AGENTPORT_INSTALL_DIR` |
| Repositório | | | `AGENTPORT_REPOSITORY` |
| Pular a checagem de atestado | | | `AGENTPORT_SKIP_ATTESTATION=1` |
| Idioma | | | `AGENTPORT_LANG` |

No Windows, o diretório padrão é `%LOCALAPPDATA%\Programs\agentport\bin`. Os
releases também estão na página de
[GitHub Releases](https://github.com/RafaelB13/agentport/releases).

Duas opções adicionais, somente para o script de shell:

- `GITHUB_TOKEN`: um token com permissão de leitura do repositório. Defina-o
  enquanto o repositório for privado. O script então baixa os assets do release
  pela API do GitHub, e o token é enviado somente para `api.github.com`.
- `AGENTPORT_DRY_RUN=1`: mostra onde estão o arquivo, as somas de verificação, o
  atestado e o diretório de instalação, e termina sem baixar nem instalar nada.

O script compara cada download com as somas SHA-256 do release e para se não
coincidirem ou se faltar uma entrada. Para lê-lo antes de executar, baixe-o
primeiro:

```bash
curl -fsSLO https://raw.githubusercontent.com/RafaelB13/agentport/main/scripts/install.sh
less install.sh
sh install.sh
```

### Homebrew

Instale e atualize com o Homebrew (o tap é `rafaelb13/homebrew-tap`):

```bash
brew install rafaelb13/tap/agentport
agentport version
brew upgrade agentport
brew uninstall agentport
```

O Homebrew é o dono da instalação. Se você instalou pelo Homebrew, o
`agentport upgrade` não substitui o executável: ele imprime `agentport foi
instalado com o Homebrew. Execute: brew upgrade agentport` e termina com
status 0. O início automático não precisa de `brew services`: o Companion sobe
com `agentport companion autostart` (veja [Início automático](#início-automático)).

### A partir do código

```bash
git clone https://github.com/RafaelB13/agentport.git
cd agentport
go build -o agentport ./cmd/agentport
```

Coloque o `agentport` resultante no seu `PATH`. Um binário compilado a partir do
código não tem número de release, então `agentport version` não mostra uma
versão de release e a checagem de atualização não se aplica a ele.

### Verificar um release

Cada release publica o `checksums.txt`, assinado com o
[cosign](https://github.com/sigstore/cosign) (keyless, ligado à identidade do
workflow de release), e um atestado de build do GitHub. Cada arquivo tem uma
entrada SHA-256, e o atestado cobre os arquivos, os SBOMs e os checksums. Para
verificar à mão, baixe o `checksums.txt`, o `checksums.txt.bundle` e o
`attestation.jsonl` do release:

```bash
VERSION=vX.Y.Z
# A identidade exige a tag exata do release, então uma execução de outra branch não é aceita.
IDENTITY="https://github.com/RafaelB13/agentport/.github/workflows/release.yml@refs/tags/${VERSION}"

cosign verify-blob \
  --bundle checksums.txt.bundle \
  --certificate-identity "$IDENTITY" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt

# Linux
sha256sum --check --ignore-missing checksums.txt
# macOS (não tem sha256sum nem --ignore-missing)
ARCH=$(uname -m | sed s/x86_64/amd64/)
grep " agentport_${VERSION}_darwin_${ARCH}.tar.gz$" checksums.txt | shasum -a 256 --check

gh attestation verify "agentport_${VERSION}_linux_amd64.tar.gz" \
  --repo RafaelB13/agentport \
  --cert-identity "$IDENTITY"
```

O `gh attestation verify` sem `--bundle` consulta o GitHub e precisa de `gh auth
login`. Para verificar sem entrar, acrescente `--bundle attestation.jsonl`.

**Verificação automática.** A partir da `v0.1.0`, os instaladores e o
`agentport upgrade` confirmam, além do SHA-256, que o arquivo foi produzido pelo
workflow de release deste repositório na tag que está sendo instalada. Se essa
confirmação falhar, a instalação é recusada. O script de instalação usa o
`gh attestation verify` quando o `gh` está instalado e, sem ele, consulta a API
de atestados do GitHub. O `agentport upgrade` usa a API. Versões anteriores à
`v0.1.0` não têm atestado; são instaladas só com a checagem de SHA-256, e o
instalador avisa disso.

Se a API de atestados estiver fora do ar ou com o limite de requisições
estourado, a instalação é recusada em vez de seguir sem a checagem. Para
instalar só com a checagem de SHA-256, defina `AGENTPORT_SKIP_ATTESTATION=1`. O
`agentport setup` e o `agentport upgrade` aplicam a mesma definição aos binários
que enviam aos servidores.

## O que é

O agentport tem três partes:

- **O Companion**, um processo em segundo plano na sua máquina. Ele mantém um
  bridge local em `127.0.0.1`, segura um túnel SSH reverso para cada servidor
  pareado e reconecta com espera de 1 a 30 segundos quando a ligação cai.
- **O servidor MCP** (`agentport mcp`), que o agente de código inicia no
  servidor por `stdio`. O agentport o registra nos agentes que encontra lá.
- **O painel**, uma página na sua máquina em que você abre, vê, agrupa e fecha
  as portas do servidor, tanto as que você abriu quanto as que um agente pediu,
  aprova os pedidos do agente e abre um terminal no servidor.

**O agente de IA é opcional.** O núcleo do agentport é o Companion e o painel:
o túnel, os encaminhamentos e o terminal funcionam sem nenhum agente. Com um
agente, você também pode pedir que ele abra portas na sua máquina, com a sua
aprovação, e verificar a ligação com a ferramenta `agentport_status`, que
informa o estado do túnel e se existe um release mais novo. Sem agente, você
mesmo abre as portas (veja [Usar sem agente de IA](#usar-sem-agente-de-ia)).

![A busca do painel aberta sobre o tema claro: itens recentes, portas abertas e sugestões à esquerda, e os detalhes e ações do next-server na porta 3025 à direita](docs/images/panel-search.png)

O agentport é um fork do [AgentClip](https://github.com/wendellrocha/agentclip),
que faz o caminho contrário (da sua máquina para o servidor). Veja
[Créditos](#créditos).

## Como funciona

```text
HOST (sua máquina)                           SERVIDOR (alcançado por SSH)

 Companion                                    agente (Claude Code, Codex, ...)
   bridge local em 127.0.0.1                    |  stdio, iniciado pelo agente
        ^                                       v
        |                                      agentport mcp
        +---- túnel SSH reverso (ssh -R) -------+
              uma conexão por servidor
```

1. `agentport setup` instala o agentport no servidor, registra o servidor MCP nos
   agentes que encontra lá, salva um **perfil** na sua máquina (o servidor, um
   token de pareamento e uma porta remota) e inicia o Companion.
2. O Companion abre um `ssh` para o servidor com um túnel reverso. Pelo túnel, o
   bridge fica acessível ao servidor, de modo que o `agentport mcp` o alcança em
   uma porta do loopback do servidor.
3. O agente inicia o `agentport mcp` no servidor por `stdio`. O servidor MCP fala
   com o bridge com um token de sessão, pelo túnel.
4. As ferramentas de portas pedem ao Companion que abra uma porta, e você aprova.
   O Companion a abre pela mesma conexão SSH (`ssh -O forward -L`, com
   ControlMaster no macOS e no Linux; no Windows, um processo `ssh` por forward),
   de modo que a porta chega só ao `127.0.0.1` da sua máquina. Nada fica
   escutando na sua rede.

Cada servidor tem o seu perfil e o seu Companion, então dois servidores nunca
compartilham token ou túnel.

## Requisitos

**Sua máquina (host)**

- macOS (Apple silicon ou Intel), Linux (amd64 ou arm64) ou Windows (amd64). O
  instalador do Windows, o Companion e os forwards são compilados no CI, mas
  ainda não foram executados em um Windows real. O terminal do servidor não está
  disponível no Windows.
- Cliente OpenSSH (`ssh`) no `PATH`. O Companion o usa para o túnel, então lê o
  seu `~/.ssh/config`, as suas chaves e o ssh-agent como de costume.
- Go 1.27 ou mais novo, só se você compilar a partir do código.

**O servidor**

- Linux ou macOS, amd64 ou arm64, com um servidor SSH em que você consegue
  entrar. O primeiro `setup` pode pedir a senha uma vez; depois disso, usa uma
  chave.
- `AllowTcpForwarding yes` na configuração SSH do servidor (`sshd_config`). O
  túnel reverso usa `ssh -R`, que o servidor recusa quando o encaminhamento está
  em `no`. O padrão do OpenSSH é `yes`; confira o valor efetivo com `sshd -T` no
  servidor.
- Um shell POSIX, porque o `setup` executa pelo SSH um conjunto curto e fixo de
  comandos.
- Opcionalmente, pelo menos um agente de código compatível instalado (veja a
  tabela abaixo). O agentport não instala agentes e funciona sem nenhum (veja
  [Usar sem agente de IA](#usar-sem-agente-de-ia)).

**Agentes compatíveis (harnesses)**

O agentport integra-se ao *harness*, o programa que executa o agente e chama as
suas ferramentas, e não ao modelo usado por ele. `setup`, `pair` e `connect`
detectam os harnesses já instalados e configuram somente esses.

| Harness | Estado | Integração |
| --- | --- | --- |
| Claude Code | Suportado | Detectado e configurado automaticamente quando instalado |
| Codex | Suportado | Detectado e configurado automaticamente quando instalado |
| Gemini CLI | Suportado | Detectado e configurado automaticamente quando instalado |
| AGY / Antigravity CLI | Suportado | O agentport cria ou atualiza a entrada MCP global |
| OpenCode | Suportado | O agentport cria ou atualiza a entrada MCP global |
| Pi Coding Agent | Suportado | O agentport instala uma extensão global |
| Outro cliente MCP | Manual | Aponte para `agentport mcp` e defina as variáveis do perfil à mão |

DeepSeek e MiMo são modelos, não harnesses: use-os por meio de um harness
suportado, como o Pi ou o OpenCode.

## Configurar um servidor

O `agentport setup` configura um servidor em um só comando:

```bash
agentport setup devbox --profile m2
ssh devbox
codex
```

Aqui, `devbox` é um alias SSH do seu `~/.ssh/config`. Depois, peça ao agente
que verifique o link: "Verifique o status do agentport." Ele chama
`agentport_status`.

A sintaxe do `setup`:

```text
agentport setup <destino-ssh> [--profile NOME] [--agent all|codex|claude|gemini|agy|opencode|pi] [--version vX.Y.Z] [--remote-port 39123] [--skip-agent] [--skip-install] [--no-start]
```

O que o `setup` faz, em ordem:

1. **Verifica o SSH.** Primeiro tenta um login por chave sem interação. Se
   funcionar, a sua configuração SSH atual é mantida como está.
2. **Cria uma chave dedicada, se preciso.** Se o servidor aceita só senha, o
   `setup` cria uma chave Ed25519 usada só pelo agentport, pede a senha uma vez
   para incluir a chave no `authorized_keys` do servidor e usa essa chave nos
   túneis seguintes. A chave fica no diretório de configuração do seu usuário
   (`agentport/keys/`), com permissões privadas.
3. **Instala o binário no servidor**, em `~/.local/bin/agentport`. Esta máquina
   baixa e verifica o binário da plataforma do servidor (ela lê o `uname` do
   servidor) e o envia por SSH. Um servidor que já tem a mesma versão ou uma mais
   nova não é alterado. Para pular esta etapa, use `--skip-install`.
4. **Registra o agentport nos agentes** encontrados no servidor, a menos que
   `--skip-agent` seja usado. `--agent` limita a um harness.
5. **Salva o perfil** na sua máquina, com o destino, o token de pareamento e a
   porta remota. Os perfis ficam em `<diretório de configuração do usuário>/agentport/profiles/`
   (no macOS, `~/Library/Application Support/agentport/profiles/`). O arquivo
   guarda o token de pareamento, então mantenha-o privado.
6. **Inicia o Companion**, a menos que `--no-start` seja usado.

Executar o `setup` de novo para o mesmo perfil gera um novo token de pareamento e
para o Companion que estava rodando para ele.

### Opções

| Opção | Significado |
| --- | --- |
| `--profile NOME` | Nome local do pareamento. Sem ele, o nome é derivado do destino. |
| `--agent NOME` | Limita a configuração a um harness: `codex`, `claude`, `gemini`, `agy`, `opencode`, `pi` ou `all` (padrão). |
| `--version vX.Y.Z` | Release a instalar no servidor. |
| `--remote-port N` | Porta do loopback do servidor usada pelo túnel reverso. Padrão `39123`; se estiver ocupada no servidor, uma porta livre é escolhida automaticamente (um `--remote-port` explícito ocupado falha). |
| `--skip-agent` | Não registra a integração MCP no servidor. |
| `--skip-install` | Não instala nem atualiza o binário no servidor. |
| `--no-start` | Conclui sem iniciar o Companion. |

### Destinos no servidor

O destino é o que você passaria ao `ssh`: um alias do `~/.ssh/config`, um nome de
host ou `usuário@host`. Porta, chave e salto ficam no config do SSH, então use um
alias para um servidor que precise deles:

```text
# ~/.ssh/config
Host devbox
  HostName 10.0.0.12
  User rafael
  Port 2222
  IdentityFile ~/.ssh/id_ed25519
  ProxyJump jumphost
```

**Planejado:** o `setup` vai receber a porta, a chave e o host de salto como
opções (`-p`, `-i`, `-J`), e também endereços IPv6 com porta
(`usuário@[2001:db8::12]:2222`). Até lá, use um alias.

## Início automático

O Companion roda na sua máquina, então precisa estar rodando para que o túnel
exista. Há duas formas de ele subir sozinho.

**Ao fazer login (disponível agora).** `agentport companion autostart enable m2`
instala o mecanismo de login do próprio sistema: um LaunchAgent em
`~/Library/LaunchAgents`, no macOS; uma unidade de usuário do systemd em
`~/.config/systemd/user`, no Linux; e uma tarefa do Agendador de Tarefas que roda
no logon, no Windows. O serviço executa `agentport companion serve m2` e o reinicia
se ele falhar. Ele não abre um segundo Companion quando já há um rodando.

```bash
agentport companion autostart enable m2
agentport companion autostart status m2
agentport companion autostart disable m2
```

O `disable` para o Companion que o serviço iniciou. Um Companion que você iniciou
por conta própria continua rodando.

**Ao conectar no servidor (planejado, F5).** O `setup` vai adicionar, depois de
perguntar a você, um bloco ao seu `~/.ssh/config`, para que conectar no servidor
inicie o Companion se ele não estiver rodando:

```text
# agentport: perfil m2
Match host 10.0.0.12 user rafael
  PermitLocalCommand yes
  LocalCommand agentport companion ensure m2
```

O bloco será delimitado pelo comentário `# agentport: perfil`, então apagar essas
linhas o remove. Até lá, não há bloco para remover.

**Se o servidor reiniciar** enquanto o Companion continua rodando na sua máquina,
o Companion restabelece o túnel sozinho, com espera de 1 a 30 segundos. O mesmo
perfil e a mesma porta remota são usados de novo.

## Uso no dia a dia

Conecte-se ao servidor como de costume e inicie o agente:

```bash
ssh devbox
codex
```

Verifique o link quando quiser, pedindo ao agente:

> Verifique o status do agentport.

O agente chama `agentport_status`, que informa se o túnel até o seu Companion
está conectado e se há um release estável mais novo. Para ver o mesmo na sua
máquina:

```bash
agentport companion status m2
```

Você pode pedir:

> Mapeie as portas deste projeto e abra o app em localhost.

O agente lista as portas em escuta no servidor e pede para abrir as que precisa,
com um motivo para cada uma. Cada pedido aparece no painel como um só pedido em
lote, mesmo com muitas portas; você aprova ou recusa todas juntas ou uma a uma.
As portas aprovadas abrem em `127.0.0.1` da sua máquina, e o agente informa a
URL local. Se a porta local estiver ocupada, o agentport usa a próxima livre e
avisa.

## Usar sem agente de IA

O agente é opcional. O Companion, o túnel reverso e o painel funcionam sozinhos,
então o agentport também serve, simplesmente, para acessar as portas de um
servidor pelo navegador, pela conexão SSH que você já tem.

Configure o servidor sem registrar nenhuma integração de agente e abra o painel:

```bash
agentport setup devbox --profile m2 --skip-agent
agentport companion open m2
```

No painel, você pode:

- **Abrir uma porta pelo número.** Pressione ⌘K (Ctrl+K no Windows e no Linux)
  ou `/`, digite a porta do servidor, por exemplo `5173`, e pressione Enter. A
  porta abre em `127.0.0.1` da sua máquina, e a linha dela mostra o selo
  **Você** em vez de **Agente**.
- **Escolher uma das portas do servidor.** A aba **Detectadas no servidor**
  lista as portas em escuta com processo, usuário e linha de comando; **Abrir
  porta** encaminha uma delas. Na busca, comece com `:` para listar só portas.
- **Gerenciar o que está aberto.** Fixe uma porta, renomeie (clique duas vezes
  no nome), troque a porta local em **Editar**, feche e reabra depois pela aba
  **Encerradas**, com as mesmas configurações ou com alterações.
- **Usar o terminal do servidor.** A aba **Terminal** abre um shell no servidor
  (não disponível no Windows). Veja [Terminal](#terminal).

Pela linha de comando:

```bash
agentport ports m2
agentport forward 5173 --profile m2
agentport forwards --profile m2
agentport unforward 5173 --profile m2
agentport companion open m2
```

`ports` lista as portas em escuta do servidor e marca as que já estão
encaminhadas, `forward` abre uma porta, como **Abrir porta** no painel, e
imprime a URL dela (`5173:3000` escolhe a porta local, `--open` abre no
navegador), `forwards` lista as portas encaminhadas, `unforward` fecha uma (ou
todas, com `--all`) e `companion open` abre o painel.

### Presets de portas

Um preset guarda um grupo de portas com um nome, por exemplo `shop` = 3002 + 5432
+ 6379, para abri-las ou fechá-las juntas com um clique. Os presets ficam por
perfil, nesta máquina.

No painel, **Salvar como preset** no cabeçalho de um grupo da aba **Abertas** (ou
com linhas selecionadas) salva essas portas. Os presets aparecem como chips acima
das portas abertas: o chip abre o preset, ou o fecha quando todas as portas dele
estão abertas, e o menu dele edita (renomear, adicionar ou remover portas) ou
apaga. Na busca (⌘K), o grupo **Presets** faz o mesmo: Enter abre ou fecha, ⌘Enter
edita.

```bash
agentport preset save shop 3002 5432:15432 6379 --profile m2
agentport preset open shop --profile m2
agentport preset close shop --profile m2
agentport preset list --profile m2
```

Abrir um preset pula as portas que já estão abertas e, se uma porta local estiver
ocupada, usa outra livre e diz qual, como o `forward`. Os encaminhamentos abertos
recebem o nome do preset como grupo, e fechar o preset fecha só esse grupo.
`save --from-group NOME` salva as portas abertas em um grupo, e `delete` apaga um
preset (as portas abertas dele continuam abertas).

O que você não tem sem agente: ninguém pede portas por você, então não há
pedidos para aprovar. As ferramentas MCP, os cartões de **Pedidos do agente** e
os comandos `agentport requests`, `approve` e `deny` valem só para pedidos que
um agente enviou. Você pode adicionar um agente depois com
`agentport connect m2`.

## O painel

O painel é uma página na sua máquina, servida em `127.0.0.1` e protegida por
token. Abra com `agentport companion open m2`.

**Busca.** Pressione ⌘K (Ctrl+K no Windows e no Linux) ou `/`, ou clique em
**Buscar** na barra superior ou no campo **Abrir uma porta** ao lado das abas.
Uma única busca, no estilo do Spotlight, encontra as portas abertas, detectadas
e encerradas, os pedidos do agente, os servidores deste computador, os comandos
do painel e a atividade. Sem nada digitado, ela mostra os itens recentes, os
pedidos pendentes, as portas abertas e algumas sugestões (captura em
[O que é](#o-que-é)).

- Comece com `>` para listar só comandos, ou com `:` para listar só portas.
- Digite um número de porta para colocar essa porta em primeiro lugar. Enter a
  abre em uma nova aba se ela já estiver encaminhada, ou a encaminha para a sua
  máquina se não estiver.
- O painel de pré-visualização à direita mostra o item selecionado: URL, estado,
  origem, donos, tempo ativo, processo, linha de comando e diretório de trabalho,
  no caso de uma porta.
- Enter executa a ação principal: abrir em nova aba, aprovar, encaminhar,
  reabrir ou executar o comando. ⌘↵ (Ctrl+Enter) executa a segunda, como copiar
  a URL, recusar ou reabrir com alterações. → ou Tab lista todas as ações do item.
- Os itens que você usou por último aparecem em **Recentes**, guardados neste
  navegador.

**Abas.** As teclas de 1 a 4 escolhem as quatro primeiras abas, e `?` lista
todos os atalhos.

- **Abertas**: as portas encaminhadas como `:remota → localhost:local`, com o
  nome, a URL e selos (Ativa, **Agente** ou **Você**, a sessão do agente,
  Fixada). Cada linha tem um botão **Abrir**, que abre o endereço (o
  [endereço nomeado](#endereços-nomeados), quando ligado) em uma nova
  aba, além de fixar, editar, detalhes (processo, PID, usuário, endereço de bind,
  linha de comando, diretório de trabalho e uma verificação de saúde TCP e HTTP)
  e fechar. Dá para filtrar por sessão de agente, agrupar por grupo, por sessão
  ou em lista, selecionar várias portas e fechar um grupo, a seleção ou tudo no
  servidor com uma só confirmação. Ao fechar, o painel diz quais sessões de
  agente serão avisadas.
- **Detectadas no servidor**: as portas em escuta do servidor que nenhum
  encaminhamento usa ainda, com **Abrir porta**.
- **Encerradas**: as portas fechadas antes, com a hora e o motivo. **Reabrir**
  usa as mesmas configurações e propõe uma porta local livre se a antiga estiver
  ocupada; **Reabrir com alterações** deixa você editá-las antes.
- **Atividade**: o que aconteceu, do mais recente para o mais antigo.
- **Terminal**: um shell no servidor (veja [Terminal](#terminal)).

**Pedidos do agente** aparecem acima das abas, um cartão por pedido: porta,
motivo, agente e pasta, por quanto tempo a aprovação vale (esta sessão, uma
hora ou até você fechar), **Aprovar** e **Recusar**. Um pedido em lote vira um
cartão com caixas de seleção. Se a porta local estiver ocupada, o cartão oferece
outra porta livre ou parar o programa (veja
[Portas ocupadas no host](#portas-ocupadas-no-host)). As teclas A e R aprovam e
recusam o pedido mais antigo.

**Logs e reinício.** **Logs**, nos detalhes de uma porta, no menu da linha e
na busca, mostra as últimas 200 linhas do serviço por trás da porta:
`docker logs` (ou Podman) para um container, `journalctl -u` para um serviço do
systemd (`--user` para uma unit do seu usuário). **Acompanhar** transmite as
linhas novas até você desligá-lo ou fechar a janela, o que também encerra o
comando no servidor; **Copiar**, **Baixar** (.txt) e **Quebrar** valem para o
que está na tela. Um processo comum não tem logs aqui, e arquivos de log nunca
são adivinhados: abra o [terminal](#terminal). **Reiniciar container** e
**Reiniciar serviço** (só units de usuário) pedem confirmação, com o nome do
container e a imagem, ou a unit; para uma unit do sistema, o painel mostra o
comando `sudo systemctl restart` para você rodar. Antes de agir, o servidor
confere que a porta ainda pertence ao mesmo container ou processo. Os dois rodam
`agentport svc` no servidor pela conexão SSH do túnel; se o agentport do
servidor for antigo demais, o painel pede para rodar `agentport upgrade`.

**Barra superior e barra de status.** A barra superior tem o servidor atual e
a troca entre os servidores deste computador (trocar com portas abertas pergunta
se você quer fechá-las ou mantê-las, com a opção de lembrar a escolha), a busca,
a política de aprovação (perguntar sempre ou lembrar nesta sessão), as
notificações, a abertura automática do painel quando um agente pede, o idioma,
o tema, a ajuda, o link do projeto e a parada do Companion. A barra de status
mostra o túnel, as sessões de agente ativas, as portas abertas, o endereço do
painel e a versão. Quando o túnel cai, um alerta mostra o último erro completo.

**Alertas de queda.** O Companion verifica o serviço de cada porta aberta a
cada 10 segundos, mais ou menos, mesmo com o painel fechado: ele se conecta à
porta local, e uma conexão que o servidor fecha na hora quer dizer que nada
responde na porta do servidor. Uma mudança só vale depois de duas verificações
seguidas, e nenhuma verificação roda com o túnel caído. Quando um serviço cai ou
volta, e as notificações estão ligadas, o Companion mostra uma notificação do
sistema ("next-server (:3025) caiu", "… voltou depois de 2 min"), no máximo
uma por porta por minuto: `osascript` no macOS, `notify-send` no Linux; no
Windows o painel mostra uma notificação do navegador. A linha ganha um selo
vermelho **Fora do ar**, cuja dica diz há quanto tempo e por quê, e um
**Voltou** verde por alguns segundos quando o serviço volta. **Silenciar
alertas**, nos detalhes, no menu da linha ou na busca, silencia uma porta.
`forwards_list` e `agentport forwards` mostram o mesmo estado: `up`, `down` ou
`unknown`, desde quando e o último erro.

**Temas.** Claro, um escuro suave (cinza-ardósia, não quase preto) ou sistema,
que acompanha a aparência do sistema operacional automaticamente. Escolha pelo
botão de tema ou pela busca (`>tema`).

**Idiomas.** O painel está em English, Português (Brasil), Español e 繁體中文.
Troque pelo botão de idioma ou pela busca (`>idioma`); veja [Idiomas](#idiomas)
para saber como o primeiro é escolhido.

`agentport companion stop m2` para o Companion. O painel não transfere arquivos.
Outro servidor é conectado com `agentport setup` em um terminal; uma tela de
conexão no painel está planejada (veja [Modo standalone](#modo-standalone)).

### Endereços nomeados

Cada porta aberta também ganha um endereço nomeado, como
`http://site.m2.localhost:47080` em vez de `http://localhost:3025`. O botão
**Abrir** e a linha da URL da aba **Abertas** usam esse endereço; o endereço
`localhost` continua nos detalhes e no botão de copiar ao lado da URL. O botão
do globo no topo abre as configurações de **Endereços nomeados**.

- **Como funciona.** O bridge local (um por máquina, compartilhado por todos os
  perfis de servidor) roda um pequeno proxy reverso em `127.0.0.1` e `::1`, nunca
  em todas as interfaces. Ele lê o nome no endereço e repassa a requisição para a
  porta local daquele forward. Os corpos passam em streaming, e server-sent
  events e WebSockets (o hot reload do Vite e do Next.js) funcionam.
- **Nomes.** O endereço é `<nome>.<perfil>.localhost`. O nome vem do rótulo da
  porta, senão do processo no servidor, senão `p<porta>` (`p3025`), em letras
  minúsculas, dígitos e hífens. Duas portas com o mesmo nome ganham `-2`, `-3`, e
  ficam com eles até fechar, inclusive entre reinícios do Companion. Escolha o seu
  próprio nome em **Editar**. `<porta remota>.<perfil>.localhost`
  (`3025.m2.localhost`) também funciona sempre.
- **Porta 80 ou 47080.** O proxy tenta primeiro a porta 80, em que os endereços
  dispensam a porta. Num endereço de loopback, a porta 80 exige privilégios de
  administrador no Linux e no macOS (o macOS só libera essa regra para bind em
  todas as interfaces, que o agentport nunca usa), então na prática o proxy usa a
  porta alternativa 47080 e os endereços terminam em `:47080`. Uma porta que outro
  programa já atende é pulada. Mude a porta alternativa em **Endereços
  nomeados**; ela vale para todos os servidores da máquina.
- **Navegadores e outros programas.** Chrome, Edge e Firefox resolvem qualquer
  nome `*.localhost` para o endereço de loopback sozinhos. No macOS o resolvedor
  do sistema também: no macOS 26, `curl`, `getaddrinfo` e o sistema de
  carregamento de URLs da Apple (o mesmo do Safari) chegam a
  `site.m2.localhost`. Se algum programa não resolver os nomes, este comando
  mostra as linhas do `/etc/hosts` para os nomes atuais. O agentport nunca edita
  o `/etc/hosts` e nunca precisa de `sudo`: adicione as linhas você mesmo, se
  quiser.

```bash
agentport hosts
```

- **Servidores de desenvolvimento.** O proxy mantém o cabeçalho `Host` original
  (o Vite aceita nomes `*.localhost` por padrão) e define `X-Forwarded-Host`,
  `X-Forwarded-Proto` e `X-Forwarded-For`. Para um servidor que só aceita
  `localhost`, ligue **Enviar Host como localhost:&lt;porta&gt;**.
- **Erros.** Um nome desconhecido responde com uma página que lista os nomes
  daquele servidor; uma porta fechada responde `502` com uma página que diz isso.
- **Desligado.** Desligue **Usar endereços nomeados** para voltar aos links
  `localhost` daquele servidor. Os agentes recebem o endereço nomeado como
  `named_url` em `ports_forward` e `forwards_list`.

## Terminal

O painel tem uma aba **Terminal** que abre um shell no servidor conectado, para rodar um comando rápido sem sair do navegador. Ela reaproveita a conexão SSH do túnel (sem novo login), é servida só para o painel em `127.0.0.1` e aceita conexões apenas da página do próprio painel. Até quatro terminais podem estar abertos ao mesmo tempo. Fechar o terminal, ou parar o Companion, encerra a sessão SSH no servidor. O conteúdo do terminal nunca é gravado em logs. No Windows, o terminal não está disponível nesta versão.

![Aba Terminal executando uname -sm no servidor](docs/images/panel-terminal.png)

## Ferramentas MCP

O agente enxerga estas ferramentas pelo servidor MCP no servidor.

| Ferramenta | Entrada | Retorna |
| --- | --- | --- |
| `agentport_status` | nenhuma | **Disponível agora.** O estado do túnel, a versão do agentport e se existe um release estável mais novo (nesse caso recomenda `agentport upgrade`). |
| `ports_list` | `include_system?`, `only_user?` | As portas TCP em escuta no servidor: porta, endereço de bind, PID, processo, uma linha de comando curta, um nome de exibição (o serviço do compose, o container, ou o projeto e o framework, como `db (shop)` ou `site · Next.js`), a imagem e os labels do compose quando o Docker ou o Podman publica a porta, a CPU (desde o scan anterior) e a memória do dono quando legíveis, e se já existe um forward. |
| `ports_forward` | `reason`, `group?`, `ports[]` de `{remote_port, label?, path?}` | Pede a sua aprovação como um pedido em lote. Para cada porta retorna o estado (`active`, `pending_approval`, `denied`, `skipped`), a porta local realmente usada, a URL com o `path` e, com os endereços nomeados ligados, `name` e `named_url` (como `http://site.m2.localhost:47080`), que o agente passa a você primeiro. Espera até 2 minutos; se você não respondeu, retorna `pending_approval`, e o agente pode consultar `forwards_list` depois. |
| `ports_unforward` | `ports[]` ou `all` | Fecha os forwards desta sessão. Nunca fecha uma porta de outra sessão. |
| `forwards_list` | nenhuma | Os forwards ativos com a origem (agente, automático ou manual), o tempo ativo, os bytes e, com os endereços nomeados ligados, `named_url`. Os forwards de outras sessões aparecem marcados como tais e não podem ser fechados por esta sessão. |
| `service_logs` | `port`, `tail?` | As últimas linhas do serviço de uma porta, 100 por padrão e no máximo 500: `docker logs` para um container, `journalctl` para um serviço do systemd. Só lê; nenhuma ferramenta reinicia um serviço. |

O agente nunca escolhe a sua porta local, e nenhuma ferramenta permite que ele
pare um processo na sua máquina. Parar um processo é decisão sua, tomada no
painel.

Se o Companion não estiver rodando quando uma ferramenta for chamada, a
ferramenta responde que o Companion está offline e orienta o agente a executar
`agentport companion start <perfil>`, que ele repassa a você.

## Várias sessões de agente

Um Companion atende cada servidor. Cada sessão de agente nesse
servidor (por exemplo, dois Claude Code em projetos diferentes, ou Claude Code e
Codex) roda o seu próprio `agentport mcp`, e todas falam com o mesmo Companion.
Cada sessão é identificada pelo agente, pelo PID, pela pasta do projeto e pelo
horário em que começou.

- Só o Companion escolhe portas locais, um pedido por vez; por isso duas sessões
  nunca recebem a mesma porta local.
- Se duas sessões pedirem a mesma porta remota, ela é aberta uma vez. As duas
  recebem a mesma URL e são donas dela. A porta fecha quando nenhuma dona precisar
  mais dela, ou quando você a fechar.
- O `ports_unforward` tira apenas a sessão que chamou da lista de donas das suas
  portas. Uma porta que outra sessão ainda usa continua aberta.
- Quando uma sessão termina, as portas que só ela usava ficam marcadas como
  "sessão encerrada" e fecham depois de 20 minutos, a menos que você as tenha
  fixado. Se o agente voltar à mesma pasta nesse prazo, ele as recupera.
- Se o Companion reinicia ou o túnel cai, os forwards que estavam abertos são
  recuperados quando a ligação volta, então as sessões de agente mantêm as suas
  portas e não precisam pedir de novo.

## Portas ocupadas no host

Quando a porta local que você pediu já está em uso na sua máquina, o forward não
falha. O Companion usa a próxima porta livre acima dela, e a mensagem diz qual
programa segura a porta ocupada, por exemplo `local port 3000 is busy: node (pid
1234)`. Se não for possível identificar o dono, a mensagem diz `another program`.
O painel oferece as escolhas abaixo; o Companion verifica a porta de novo antes de
abri-la (o dono é identificado pelo `internal/hostport`).

| Quem segura a porta | O que a janela oferece |
| --- | --- |
| Um processo seu (node, vite, python) | Usar outra porta, ou parar o processo: SIGTERM e, após 5 segundos, SIGKILL (`taskkill` no Windows). |
| Um serviço que reinicia sozinho (`brew services`, LaunchAgent, systemd user) | Usar outra porta, ou parar o serviço com o comando certo (por exemplo `brew services stop php`), mostrado antes de executar. |
| Um contêiner Docker | Usar outra porta, ou `docker stop <contêiner>`. Nunca o daemon do Docker. |
| Outro usuário ou o sistema | Usar outra porta. Parar fica desativado e explicado. O painel nunca pede senha de administrador. |

Depois de uma parada, o Companion verifica a porta de novo. Se ela continuar
ocupada, usa a porta alternativa e registra isso na atividade.

## Modo standalone

**Planejado.** `agentport open` vai abrir o painel sem nenhum perfil, com uma tela
para conectar a um servidor. Ela vai sugerir conexões encontradas na sua máquina,
sem enviar nada para lugar nenhum:

- os hosts de `~/.ssh/config` e dos seus arquivos `Include` (entradas com
  curinga, como `Host *.corp`, são ignoradas), com usuário, porta, chave e host de
  salto resolvidos por `ssh -G <alias>`;
- a configuração do Remote-SSH do VS Code;
- as sessões `ssh` abertas agora, marcadas como "conectado agora";
- no Windows, as sessões salvas do PuTTY.

O histórico do terminal (`~/.zsh_history`, `~/.bash_history`) só é usado se você
marcar uma opção para essa busca. O `known_hosts` não é fonte, porque os nomes
costumam estar em hash. Cada sugestão tem **Testar** (`ssh -o BatchMode=yes`, para
ver se a chave autentica, se pede senha e se o agentport já está instalado) e
**Configurar** (o mesmo fluxo do `setup`). Você também pode digitar
`usuário@ip`.

## Idiomas

O agentport tem quatro idiomas: inglês (padrão), português (Brasil), espanhol e
繁體中文 (chinês tradicional, como usado em Taiwan).

A linha de comando, o `help`, os instaladores e o Companion escolhem o idioma pelo
ambiente, nesta ordem:

1. `AGENTPORT_LANG`
2. `LC_ALL`
3. `LC_MESSAGES`
4. `LANG`

A primeira variável definida decide, como na biblioteca C. `pt`, `pt_BR`, `pt_PT` e
valores parecidos dão português (Brasil); `es` e `es_*` dão espanhol; `zh_TW`,
`zh_HK`, `zh_MO` e `zh-Hant` dão chinês tradicional. `C`, `POSIX` e qualquer outro
valor, inclusive `zh_CN` e `zh-Hans`, dão inglês. Assim, `LANG=pt_BR.UTF-8
agentport help` imprime em português, e `AGENTPORT_LANG=en` força o inglês.

A página do Companion usa, nesta ordem: `?lang=pt-BR` no endereço, o idioma
preferido do navegador, o idioma que o processo do Companion detectou como acima e,
por fim, o inglês.

A linha de comando e o Companion têm catálogos para português (Brasil), espanhol e
chinês tradicional. Os instaladores têm mensagens em inglês e em português (Brasil).
As mensagens de erro técnicas ficam em inglês de propósito, para poderem ser
pesquisadas. Nomes de comandos, caminhos e nomes de processos não são traduzidos.

## Segurança

- O bridge escuta somente em `127.0.0.1`. O servidor o alcança apenas pelo túnel
  SSH que o Companion abriu.
- O servidor faz parte da sua base de confiança. Um agente no servidor só alcança
  o bridge com o token de sessão que o Companion registra para ele.
- O token de pareamento fica no arquivo do seu perfil. Não coloque perfis nem
  tokens em arquivos que vão para o repositório de um projeto.
- A página do Companion fica em `127.0.0.1` e exige um token que está na própria
  URL. Não compartilhe essa URL: ela é uma visão do seu Companion.
- Os releases são gerados por um único workflow, com checksum SHA-256, assinatura
  cosign, atestado de build e uma verificação `govulncheck` dos binários. Veja
  [Verificar um release](#verificar-um-release).

Para as ferramentas de portas e o painel:

- Os forwards fazem bind somente em `127.0.0.1` da sua máquina. Não há opção para
  `0.0.0.0` na versão 1.
- O destino de um forward é sempre `127.0.0.1:<porta>` no servidor, então o
  túnel não pode ser usado para alcançar outros hosts da rede do servidor.
- Você aprova cada porta que o agente pede, a menos que escolha "sempre" para ela.
- Portas bloqueadas (22, 2375, 2376) e um limite de forwards simultâneos por perfil.
- Parar um processo na sua máquina só é possível pelo painel, com confirmação, e
  nunca com privilégios de administrador. Não é uma ferramenta MCP.
- O proxy dos endereços nomeados escuta só em `127.0.0.1` e `::1`, responde só a
  nomes `*.localhost` (uma defesa contra DNS rebinding), recusa requisições de
  proxy (URLs absolutas, `CONNECT`) e nunca encaminha para o bridge nem para a
  API de controle de um Companion.

## Atualização

O `agentport upgrade` baixa o release estável mais recente para esta máquina,
confere o SHA-256 e o atestado, e substitui este executável. Depois atualiza todos
os servidores salvos, na ordem abaixo.

1. Esta máquina baixa e verifica o binário (a etapa mais lenta; a saída avisa).
2. Cada servidor é atualizado. Uma falha em um servidor não interrompe os demais,
   e o resumo nomeia cada perfil que falhou.
3. Só então os Companions em execução são parados, o executável local é
   substituído e esses Companions são iniciados de novo. A troca local fica por
   último porque é a única etapa difícil de desfazer.

Se esta máquina já está na release mais recente, nada é baixado nem substituído
aqui; só os servidores que estiverem atrás são atualizados.

**Com o Homebrew**, o binário pertence ao keg do Homebrew, então o `agentport
upgrade` não o substitui. Ele imprime `agentport foi instalado com o Homebrew.
Execute: brew upgrade agentport` e depois atualiza todos os servidores salvos para
a versão deste binário, como em qualquer instalação. Para levar esta máquina a um
release mais novo, execute `brew upgrade agentport`; o próximo `agentport upgrade`
traz os servidores para essa versão.

Defina `AGENTPORT_SKIP_ATTESTATION=1` somente se você aceitar apenas a checagem de
SHA-256.

O Companion verifica se existe um release estável mais novo ao iniciar e, no
máximo, uma vez a cada 24 horas, compartilhando essa checagem entre os perfis. Um
release mais novo aparece na página do Companion e em `agentport_status`.

## Desinstalação

1. **Pare o início automático e o Companion** de cada perfil:

   ```bash
   agentport companion autostart disable m2
   agentport companion stop m2
   ```

2. **Remova a entrada do agentport de cada harness** no servidor:

   ```bash
   agentport uninstall m2 --agent claude
   ```

   Repita para cada harness que você configurou. Isso remove somente a entrada ou
   a extensão do agentport. Não remove o próprio agente.

3. **Remova o binário** do servidor, se nenhum outro perfil o usar:

   ```bash
   ssh devbox 'rm -f ~/.local/bin/agentport'
   ```

4. **Remova os arquivos locais**: o perfil em
   `<diretório de configuração do usuário>/agentport/profiles/m2.json`, a chave
   dedicada em `<diretório de configuração do usuário>/agentport/keys/` (se uma
   foi criada) e os logs em `<diretório de cache do usuário>/agentport/logs/`.

5. **Remova o binário** da sua máquina:
   - Homebrew: `brew uninstall agentport`.
   - Script de instalação ou código-fonte: apague o arquivo `agentport` do diretório
     de instalação (por padrão `~/.local/bin`, no macOS e no Linux, e
     `%LOCALAPPDATA%\Programs\agentport\bin`, no Windows).

**Planejado:** o `uninstall` vai remover também o bloco do `~/.ssh/config` que o
`setup` adiciona, e um comando vai apagar um perfil.

## Solução de problemas

**O Companion não está rodando.** Inicie-o com `agentport companion start m2`, ou
ative o [início automático](#início-automático). O `agentport companion status m2`
informa se ele está rodando e por que o túnel está caído.

**O túnel cai o tempo todo.** Veja o caminho do log com `agentport logs m2`, ou
exporte-o com `agentport logs m2 --export ./agentport-m2.log`. Para registrar
eventos do túnel enquanto você reproduz o problema:

```bash
agentport companion stop m2
agentport companion start m2 --verbose
```

O modo verbose registra os eventos e os erros do túnel. Ele nunca registra tokens
nem conteúdo.

**O `setup` continua pedindo a senha.** O servidor não está aceitando login por
chave pública para o seu usuário, ou o `~/.ssh/authorized_keys` não pode ser
escrito. Verifique primeiro se o login por chave funciona com o `ssh` comum; o
`setup` só consegue adicionar a chave dedicada quando a senha funciona uma vez.

**"could not verify the build attestation".** A API de atestados não foi
alcançada, ou o release não tem atestado. Verifique a sua rede ou instale o `gh`
e tente de novo. Defina `AGENTPORT_SKIP_ATTESTATION=1` somente se você aceitar a
checagem de SHA-256 apenas.

**"SSH destination must not start with a dash".** O destino parece uma opção.
Informe um host, um alias ou `usuário@host`.

**O `upgrade` diz que o agentport foi instalado com o Homebrew.** Execute
`brew upgrade agentport`, como a mensagem indica.

**O `agentport doctor` diz que o bridge está indisponível.** Inicie o Companion de
um perfil. O `doctor` verifica só o bridge local; o `companion status` também
informa o túnel.

## Desenvolvimento

Build, testes, processo de release e catálogos de mensagens estão em
[DEVELOPMENT.md](DEVELOPMENT.md). As regras de contribuição estão em
[CONTRIBUTING.md](CONTRIBUTING.md), e a política de segurança em
[SECURITY.md](SECURITY.md). A referência de comandos é o [COMMANDS.md](COMMANDS.md).

**Harness ponta a ponta.** `test/e2e` sobe um `sshd` descartável no Docker e verifica,
contra ele, os forwards por um ControlMaster real, os conflitos de porta e o scanner
de portas dentro do Linux. Precisa do Docker rodando e não toca no seu `~/.ssh`:

```bash
test/e2e/run.sh
go test -tags e2e -v -count=1 ./test/e2e/
```

Um `go test ./...` comum não executa o harness.

**Planejado (F7):** o mesmo harness vai executar o `setup` e as ferramentas de portas
de ponta a ponta, quando forem integrados.

## Créditos

O agentport nasceu como fork do [AgentClip](https://github.com/wendellrocha/agentclip),
de [Wendell Rocha](https://github.com/wendellrocha), distribuído sob a licença MIT.
Reaproveitamos a base do Companion, o túnel SSH reverso, o servidor MCP por stdio,
o registro automático nos agentes e o pipeline de releases verificáveis. Obrigado
ao projeto original. 💙

## Licença

Distribuído sob a [licença MIT](LICENSE). A licença mantém o copyright do projeto
original AgentClip, junto com o copyright do agentport.
