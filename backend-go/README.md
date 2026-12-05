# backend-go — Go-инкремент бэкенда «НавигаторПедагога»

Инкрементальная миграция с Node на Go: часть маршрутов обрабатывается нативно,
всё остальное реверс-проксируется на Node (`NODE_UPSTREAM`), пока не перенесено.
Оба сервиса работают с одной SQLite-базой в WAL-режиме и принимают токены друг друга.

## Нативные маршруты

| Маршрут | Что делает |
|---|---|
| `GET /healthz` | проверка для systemd |
| `GET /api/health` | как у Node: ok, liveAiMode, provider, database, time (+`runtime:"go"`) |
| `POST /api/auth/login` | bcrypt + JWT (HS256, payload `{uid}`) — совместим с jsonwebtoken |
| `GET /api/auth/me` | текущий пользователь (mapUser) |
| `GET /api/ai/status` | liveMode + провайдер + quickActions |
| `GET /api/ai/quick-actions` | быстрые действия с персональным текстом |
| `GET /api/ai/chat` | история чата + прогресс диагностики |
| `POST /api/ai/chat` | ответ ассистента; canned-ответы офлайн-справочника отфильтрованы из истории модели |
| `GET /api/ai/roadmap` | дорожная карта: последняя approved + proposal (как в Node) |
| `POST /api/ai/roadmap/generate` | синхронно или `{"background":true}` → 202 + `jobId` |
| `GET /api/ai/roadmap/generation/:id` | статус фоновой генерации |

Всё остальное (диагностика, портфолио, мероприятия, группы, тесты и т.д.)
проксируется на Node без изменений.

## Конфигурация (совместима с .env Node)

| Переменная | Назначение |
|---|---|
| `GO_PROXY_ADDR` | адрес прослушивания (по умолчанию 127.0.0.1:8080; на VPS — 127.0.0.1:4001) |
| `NODE_UPSTREAM` | origin Node, обязателен, например `http://127.0.0.1:4000` |
| `NP_DB_PATH` / `DB_PATH` | путь к общей SQLite (fallback читает DB_PATH, как Node) |
| `JWT_SECRET` | тот же секрет, что у Node |
| `TOOKEN_API_KEY` | ключ ИИ-провайдера Tooken |
| `TOOKEN_MODEL` / `TOOKEN_SEARCH_MODEL` | `qwen3.8-flash` / `gpt-5.6-luna` по умолчанию |

## Вложения ИИ-чата

Страница без JavaScript: `/api/ai/chat/view` (на демо — `/demo/api/ai/chat/view`).
Вход на ней отдельный, с защищённой cookie. При проксировании задайте
`NP_CHAT_PAGE_PATH=/demo/api/ai/chat/view` и `NP_CHAT_PAGE_ORIGIN=https://cn573832.tw1.ru`.

В общей SQLite остаются сообщения и метаданные вложений: имя, тип, размер,
внутренний ключ, SHA-256 и время создания. Доступ определяется владельцем
сообщения. Содержимое хранится отдельно:

- **MinIO:** заранее создайте закрытый bucket. Задайте `NP_CHAT_S3_ENDPOINT`,
  `NP_CHAT_S3_BUCKET`, `NP_CHAT_S3_ACCESS_KEY`, `NP_CHAT_S3_SECRET_KEY`;
  `NP_CHAT_S3_REGION` опционален. Ключу приложения нужны операции записи,
  чтения и удаления объектов в выделенном bucket. Не публикуйте MinIO через
  публичный прокси; секреты храните вне репозитория.
- **Локальная разработка:** вместо S3 задайте `NP_CHAT_FILES_DIR` — существующий
  закрытый каталог вне web-root. Не задавайте обе настройки одновременно.
- Если ни одно хранилище не настроено, остаётся обычный текстовый чат.

Скачивание идёт через Go (`GET /api/ai/chat/files/{id}` для Bearer API), с
повторной проверкой владельца и хэша. Клиент не получает адрес хранилища,
внутренний ключ или подписанную ссылку, которую можно передать другому человеку.

На сообщение принимается до пяти непустых TXT/MD/CSV в UTF-8 по 256 КиБ.
Tooken получает не более первых 6000 символов каждого файла; сырой текст
вложения не добавляется в историю сообщений. Ответ можно сохранить как TXT
или Markdown. Этот режим предназначен для учебных материалов без персональных
данных учащихся. Сквозная проверка с живым MinIO и прокси, журнал доступа,
антивирусная проверка, квоты и политика хранения/удаления нужны перед
использованием с реальными школьными данными. Пока при сбое записи приложение
пытается удалить незакреплённые объекты; автоматической сверки и очистки нет.

## Разработка

```bash
go mod tidy
go test ./...        # прокси, JWT, логин, чат, фоновая генерация карты
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o np-go-linux-amd64 .
```

## Деплой на VPS (Timeweb Cloud, /opt/np)

1. Загрузить `np-go-linux.tar.gz` в public_html хостинга (файловый менеджер).
2. На VPS (COM-консоль Timeweb):
   ```bash
   cd /opt/np
   curl -O https://cn573832.tw1.ru/np-go-linux.tar.gz
   tar -xzf np-go-linux.tar.gz -C /opt/np/go
   cp /opt/np/go/np-go.service /etc/systemd/system/
   systemctl daemon-reload
   # smoke-тест без systemd:
   GO_PROXY_ADDR=127.0.0.1:4001 NODE_UPSTREAM=http://127.0.0.1:4000 \
     NP_DB_PATH=/opt/np/backend/src/data/navpedagoga.sqlite \
     JWT_SECRET=<из .env> TOOKEN_API_KEY=<из .env> /opt/np/go/np-go &
   curl -s 127.0.0.1:4001/api/health   # ожидаем runtime:go
   systemctl enable --now np-go
   ```
3. Переключить трафик 443 с Node (4000) на Go (4001) — в зависимости от того,
   кто терминирует TLS (см. `ss -tlnp`), либо правкой nginx/терминатора,
   либо env Node → порт Go. Не переключать, пока `curl 127.0.0.1:4001` зелёный.

## Отличия от Node (осознанные)

- Rate limit построения карты считается по пользователю, а не по IP: за
  PHP-прокси демо у всех клиентов один IP (в Node это делило лимит 6/мин на всех).
- Провайдеры SmartAPI/Groq не поддержаны в нативных маршрутах: без
  `TOOKEN_API_KEY` ИИ-маршруты честно уходят в офлайн-режим (или их можно
  оставить на Node, не переключая `/api/ai/*`). Продакшн использует Tooken.
- `mailDelivery` в `/api/health` всегда false — почта настраивается в Node
  (MAIL_RELAY_URL / SMTP / Brevo), см. deploy/mail-relay.php.
