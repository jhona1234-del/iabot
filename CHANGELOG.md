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
