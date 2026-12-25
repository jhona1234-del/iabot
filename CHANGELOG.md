## 1.8.2
- Modo **Zero-YAML** para a **Amazfit Band 7 (HA Pulse)**: perguntas (`/thor`, atalhos rápidos e Gemini) e exportação de arquivos `.log`/`.json` no Telegram agora funcionam pelo próprio `POST /api/send_telegram` (`rest_command.herbie_telegram?return_response`), sem precisar editar o `configuration.yaml`

## 1.8.1
- Exportação de logs da **Amazfit Band 7 (HA Pulse)** como arquivo real `.log`/`.json` via Telegram (`sendDocument`) em `POST /api/ask` (`action: "export_logs"`) e `POST /api/band/logs`

## 1.8.0
- Novo endpoint `POST /api/ask` para perguntas vindas da **Amazfit Band 7 (HA Pulse)** via `rest_command.iabot_ask?return_response`, com suporte opcional a `send_telegram` e `telegram_target`

## 1.7.9
- Novo comando `/compras` (`/lista`, `/smartcart`) e suporte por voz/texto para o Herbie enviar o botão clicável **`🛒 Abrir SmartCart (HTTPS)`** com o link externo `trycloudflare.com` e resumo da lista

## 1.7.8
- Integração nativa com o **SmartCart (Lista de Compras Inteligente)**: nova ferramenta `lista_compras` no Herbie (adicionar itens, listar pendências, ver sugestões de reposição e consultar histórico de preços) e contexto automático via `sensor.lista_compras_status`

## 1.7.7
- Volume mínimo automático de **50%** nas falas do Herbie na **Caixa Xiaomi** e no **Banheiro (Nest)** (mantendo pedidos explícitos de volume como *"no 40"* e preservando volumes acima de 50%)
- **TV do Quarto (Google TV Aiwa)** volta automaticamente para o app/tela anterior após o Herbie falar (fecha o overlay do Cast sem desligar a TV e reabre o app capturado como SmartTube, etc.)
- Roteamento multi-turno garantido (histórico de ferramentas + fallback automático no servidor para TV/Nest/Caixa/Alexa em pedidos consecutivos, sem vazar áudio no Telegram)

## 1.7.6
- Novo endpoint `POST /api/assist` para integrar o Herbie nativamente ao Assist do Home Assistant (`custom_components/herbie_assist`)
- Integração **Antigravity → HA**: endpoints `/api/antigravity/event` e `/api/antigravity/status`, sensor `sensor.antigravity_status`, contexto no Herbie e notificação de conclusão exclusivamente para o admin (Jhonatan)

## 1.7.5
- Volume inteligente em passos de 10% (`delta: +10/-10` com `prefer_playing: true`), ajustando automaticamente as saídas que estiverem tocando (ou as marcadas se estiver tudo parado)
- Novas rádios verificadas adicionadas às favoritas: **K-LOVE Pop**, **Air1** e **ChristianRock.net**

## 1.7.4
- Troca instantânea de rádios com 1 clique na Caixa Xiaomi e Google Nest: envia `media_stop` + pausa de 800ms antes do novo `play_media` quando o player já está tocando, evitando que o DLNA pare no 1º clique

## 1.7.3
- Correção da troca de rádios com **1 clique**: pre-buffer concluído antes de cancelar o stream anterior por jogador e mapeamento corrigido da `TV da Sala` (`media_player.tv_sala_3`)
- Suporte a múltiplas saídas combinadas por vírgula (ex.: `"Caixa Xiaomi, Banheiro (Nest), Alexa (Echo Dot)"`) para checkboxes do Lovelace e comandos de voz
- Previsão do tempo dos próximos **7 dias** (`weather.get_forecasts`) injetada no contexto do Herbie em português (máxima, mínima, condição e chuva)
- Roteamento inteligente de resposta no Telegram/voz: responde no Telegram quando pedido (*"responde aqui"*) ou fala direto na caixa/Nest/Alexa sem duplicar áudio no Telegram

## 1.7.2
- Novo **Centro de Áudio da Casa** multi-saída: suporte simultâneo para Caixa Xiaomi (DLNA), Google Nest (Banheiro), TV do Quarto, TV da Sala, grupos (`Caixa + Banheiro`, `Todas`) e avisos nas Echo Dot (`Alexa (Echo Dot)`, `Todas + Alexa` via `notify.alexa_media`)
- Proxy de rádio `/api/mdz16/radio.mp3` agora isola o stream por jogador (`?player=...`), permitindo múltiplas saídas tocando juntas sem derrubar umas às outras
- Novo endpoint `POST /api/mdz16/volume` e parâmetro `target` em `/play_radio`, `/stop`, `/ask` e na ferramenta `caixa_xiaomi_mdz16` do Herbie (`destino`)

## 1.7.1
- Novo dia alimentar do pet com virada configurável (padrão às **05:00** da manhã): refeições entre `00:00` e `04:59` contam automaticamente no dia anterior (tanto nos botões do HA quanto pelo Herbie no Telegram)
- Suporte a lançamento retroativo explícito (`data: YYYY-MM-DD`) via Herbie (`registrar_consumo_pet`) e na API `/api/thor/log`
- Exposição de `dias_7d`, `dia_referencia` e `virada_dia` nos sensores do Thor para sincronizar o gráfico de 7 dias com os dias lógicos do SQLite

## 1.7.0
- Correção definitiva do estouro/chiado no final do TTS: extração correta apenas do chunk `data` do WAV retornado pelo Gemini, descartando os metadados C2PA/SynthID do final antes de codificar
- Respostas de voz e modelos mais estáveis: `thinkingConfig` em nível `low` nos modelos Gemini 3/4, timeouts ampliados (25s texto / 40s áudio) e retry automático em sobrecarga (503/429)
- Removido o modelo descontinuado `gemini-2.5-flash-lite` da fila padrão e das configurações salvas; chave da API movida para o cabeçalho HTTP `x-goog-api-key` (sem aparecer nos logs)
- Lista ordenada de rádios favoritas da Caixa Xiaomi (CC247, K-LOVE, K-LOVE 2000s/90s/80s, Rede Mensagem, Novo Tempo, Antena 1 POA, Continental POA, Atlântida POA, The Breeze) com endpoint `GET /api/mdz16/radios` e suporte por nome
- Ferramenta `caixa_xiaomi_mdz16` aprimorada para o Herbie tocar rádios favoritas pelo nome e falar na caixa de forma assíncrona sem interromper o áudio escolhido

## 1.6.9
- Rádio contínua na Caixa Xiaomi (MDZ-16): resposta `HTTP 200 OK` com `Accept-Ranges: none` (sem `Content-Length` artificial e sem `icy-*`), eliminando o seek do LibVLC aos 4s e mantendo a rádio tocando sem cortes
- Correção do corte e chiado no final dos áudios de voz (TTS do Herbie): substituído o corte abrupto por limpeza de ruído apenas na cauda + fade-out suave de 40ms + 250ms de silêncio final no Opus
- Changelog atualizado com o histórico completo das versões recentes para exibição nas atualizações do Home Assistant

## 1.6.8
- Remoção de cabeçalhos `icy-*` no proxy `/api/mdz16/radio.mp3` para compatibilidade com `libavformat_plugin.so` da Caixa Xiaomi (MDZ-16)
- Correção do endpoint `/api/mdz16/stop` quando o player DLNA já estava ocioso (fallback seguro para `shell_command.mdz16_comando`)

## 1.6.5
- Streaming DLNA nativo para a Caixa Xiaomi (MDZ-16) em MP3 (`libmp3lame`) via `media_player.caixa_xiaomi`
- Áudio de resposta do Herbie (`/api/mdz16/tts.mp3` e `/api/mdz16/ask`) 100% em RAM, sem gravar arquivos em disco
- Pre-buffer de 32 KB no proxy de rádio e proxy HTTPS/TLS transparente para rádios Triton (como CC247)

## 1.6.4
- Integração inicial da Caixa Xiaomi (MDZ-16) com endpoints REST (`/api/mdz16/radio`, `/api/mdz16/play_radio`, `/api/mdz16/stop`, `/api/mdz16/ask`) e ferramenta `caixa_xiaomi_mdz16` para controle por voz/chat pelo Herbie

## 1.6.3
- Ajustes no cuidado do Thor: resumo da janela correta à noite, comida/água unificados e alertas proativos antes de dormir

## 1.6.2
- Restaurada personalidade humana, calorosa e parceira do Herbie (em áudio e texto) com histórico persistente em SQLite (`/config/iabot_history.db`) e aba Conversas no painel
- Function Calling nativo do Gemini para controle do HA e registros/exclusões do pet sem esquecimento de tags
- Injeção completa do sensor da planta Ficus, clima de Canoas e entidades atualizadas no contexto em tempo real
- Atalho determinístico instantâneo (`+26g`, `+15g +5ml`), API REST 1-toque (`/api/thor/log`, `/api/thor/undo`, `/api/thor/summary`) e configuração genérica do pet (`pet_name`, metas)
- Sensores `sensor.thor_comida_hoje` e `sensor.thor_agua_hoje` com `state_class: measurement`, extrato do dia, médias 7d e reset automático à meia-noite
- TTS limpo falando apenas a resposta natural (sem cortar tabelas) e timeout individual de 15s por modelo na fila de fallback

## 1.5.5
- Adicionado suporte nativo ao ffmpeg para voz natural do Gemini
- Exclusão real de registros do Thor via SQLite (/thor apagar ID)
- Filtro de entidades visíveis e comandos /voz, /audio e /texto no Telegram

## 1.5.0
- Integração inicial com banco SQLite local (/config/thor.db)
