# Лабораторная работа 4 — gRPC и события

## Запуск

Команды выполняются из корня TripGo в Linux, macOS или WSL2.
Нужны Docker, tripgoctl, make и Go согласно go.mod.

```bash
tripgoctl environment start
tripgoctl connect
make generate
make migrate
make lint
make test
make test-integration
make run
```

environment.toml содержит lab = 4 и компоненты postgres, observability,
push, redpanda. Адреса PostgreSQL, Push Service, брокера и Console выдаёт
tripgoctl connect. Не переносите адреса из чужого .env.

Makefile читает .env.example, затем локальный .env. Для запуска напрямую
через go run переменные должны быть экспортированы в окружение процесса.
В .env могут остаться значения от ЛР3: заново выполните tripgoctl connect.

## Конфигурация

| Переменная | Назначение |
|---|---|
| GRPC_ADDR | Адрес входящего gRPC, пример :9091 |
| PUSH_GRPC_ADDR | Адрес gRPC-заглушки из tripgoctl |
| PUSH_REQUEST_TIMEOUT | Таймаут отдельного push-вызова |
| BROKER_BROKERS | Адреса брокеров через запятую, из tripgoctl |
| BROKER_REQUEST_TIMEOUT | Таймаут публикации, коммита и административного запроса |
| BROKER_DELIVERY_INTERVAL | Интервал ожидания восстановления DLQ/коммита |
| TRIP_EVENTS_TOPIC | trip.events.v1 |
| TRIP_COMMANDS_TOPIC | trip.commands.v1 |
| TRIP_COMMANDS_DLQ_TOPIC | trip.commands.v1.dlq |
| CONSUMER_GROUP | trip-service |
| CONSUMER_WORKERS | Максимум одновременно обрабатываемых партиций |
| CONSUMER_BATCH_SIZE | Максимум сообщений, получаемых одним PollRecords |
| SHUTDOWN_TIMEOUT | Общий бюджет остановки приложения |

Все перечисленные переменные проверяются при запуске.
PUSH_HTTP_URL больше не используется: HTTP-реализация push-гейтвея заменена.
Остальные настройки HTTP, PostgreSQL, позиции и OTLP остаются из предыдущих работ.

## Генерация protobuf

```bash
make generate
```

Цель генерирует OpenAPI, protobuf и gomock. Результат protobuf находится в
internal/generated/{trip,push}/v1, моки — рядом с тестами.
Генерация protobuf использует scripts/protogen: чистый Go-компилятор
protocompile и официальные protoc-gen-go/protoc-gen-go-grpc, закреплённые
в go.mod. Отдельный protoc или buf устанавливать не требуется.
Генератор обрабатывает оба исходных .proto с информацией о комментариях.
Сгенерированные файлы добавляются в Git; вручную они не редактируются.
Контракт push.proto из курса не изменяется.

## gRPC

Сервис tripgo.trip.v1.TripService работает параллельно с HTTP.

| Метод | HTTP-операция |
|---|---|
| CreateTrip | POST /api/v1/trips |
| GetTrip | GET /api/v1/trips/{tripId} |
| FinishTrip | POST /api/v1/trips/{tripId}/finish |
| AddPosition | POST /api/v1/trips/{tripId}/positions |
| ListPositions | GET /api/v1/trips/{tripId}/positions |

Оба транспорта получают одни экземпляры usecase из internal/container.
Обработчики gRPC находятся в internal/grpc/trip, преобразования — в
internal/grpc/convert. В домен и usecase protobuf-типы не передаются.
ListPositions возвращает весь маршрут, как HTTP. Неиспользуемые поля
чернового proto from/to/limit удалены с резервированием номеров и имён.
WatchTripPositions не реализован.

| Доменная ошибка | gRPC | HTTP |
|---|---|---|
| ValidationError | INVALID_ARGUMENT | 400 |
| ErrTripNotFound | NOT_FOUND | 404 |
| ErrTripCompleted | FAILED_PRECONDITION | 409 |
| ErrDriverBusy | ALREADY_EXISTS | 409 |
| Прочая | INTERNAL | 500 |

Маппинг находится в internal/grpc/domainerror. Внутренние ошибки и паники
логируются, клиент получает безопасное сообщение.
Установлены recovery и interceptor наблюдаемости: логи, спаны и метрики.
Включены grpc_health_v1 и reflection.

```bash
grpcurl -plaintext localhost:9091 list
grpcurl -plaintext -d '{"service":"tripgo.trip.v1.TripService"}' localhost:9091 grpc.health.v1.Health/Check
grpcurl -plaintext -d '{"trip_id":"ВАШ_UUID"}' localhost:9091 tripgo.trip.v1.TripService/GetTrip
```

## Push Service

internal/gateway/push реализует прежний RequestPosition через SendPush.
Соединение создаётся один раз и закрывается при остановке.
Каждый вызов получает context.WithTimeout с PUSH_REQUEST_TIMEOUT.
Код статуса записывается в rpc.client.duration и диагностический лог;
ошибка с исходным gRPC-кодом возвращается существующему воркеру.
Исходные usecase ЛР3, пул воркеров и их тесты для этой замены не изменяются.

## Топики и сообщения

| Топик | Формат | Ключ | Назначение |
|---|---|---|---|
| trip.events.v1 | TripCompletedEvent, JSON | trip_id | Событие успешного завершения |
| trip.commands.v1 | CreateTripCommand, JSON | driver_id | Команда создания поездки |
| trip.commands.v1.dlq | Исходные байты и заголовки | исходный ключ | Необработанная команда |

Топики создаёт окружение, сервис их не создаёт.
Схемы: contracts/events/README.md. Пример команды: docs/create-trip-command.json.
Неизвестные поля JSON игнорируются; обязательные поля проверяются.
Времена — RFC3339, деньги — целые рубли.

Заголовки события: event_type=trip.completed, event_id,
content-type=application/json. event_id — UUID, создаётся один раз;
значения в теле и заголовке совпадают.

При успешном завершении общий декоратор publishcompletion вызывает producer
после коммита поездки. Он используется и HTTP, и gRPC.
Ошибка публикации записывается в Error и tripgo.events.published{result=error},
но не превращает успешное завершение в ошибку API: HTTP возвращает 200.

**Где теряется событие:** процесс может завершиться после коммита БД до
публикации; публикация может завершиться ошибкой или по отменённому контексту.
В БД событие не сохраняется и после перезапуска не восстанавливается.
При неопределённом результате публикации возможен и дубль. Transactional
outbox относится к ЛР5; здесь он намеренно отсутствует.

## Consumer и идемпотентность

Группа trip-service читает trip.commands.v1 с отключённым автокоммитом.
Проверяется JSON, обязательные поля, content-type и соответствие ключа driver_id.

1. Usecase processcommand открывает транзакцию через существующий TxManager.
2. Транзакционная advisory-блокировка по command_id сериализует дубли,
   в том числе доставленные с разными ключами.
3. Если command_id уже обработан, возвращается duplicate.
4. Иначе существующий create-usecase создаёт поездку и историю в той же
   транзакции. Вложенный TxManager.Do переиспользует текущую транзакцию.
5. Вставляется processed_commands. Конфликт вставки откатывает всю новую
   поездку и трактуется как дубль.
6. Offset коммитится после успешного результата.

Миграция 00005 добавляет inbox по contracts/schema.md. Простой SELECT
перед INSERT не обеспечивал бы защиту от конкурентных дублей.
Гарантия доставки — at-least-once; уникальность бизнес-эффекта обеспечивает
транзакция и command_id. Новый command_id при занятом водителе — конфликт,
а прежний command_id — duplicate, даже если поездка уже завершена.

Один пакет работы содержит сообщения одной партиции. Ограниченное число
воркеров обрабатывает разные партиции, внутри каждой — последовательно.
До окончания пакета ребалансировка удерживается BlockRebalanceOnPoll.
При потере поколения группы некоммитнутые offsets возвращаются для
повторной доставки, затем consumer переподключается к группе.

## Ошибки и DLQ

Любая ошибка декодирования, валидации или бизнес-обработки отправляет команду
в DLQ. Повторного выполнения неуспешной бизнес-команды нет, включая ошибки БД.
В исходное сообщение добавляются:

- dlq.reason;
- dlq.error;
- dlq.original_topic;
- dlq.original_partition;
- dlq.original_offset;
- dlq.occurred_at.

Запись в DLQ логируется уровнем Error. Offset коммитится только после
подтверждённой записи в DLQ. Если сам DLQ временно недоступен, повторяется
доставка уже подготовленного DLQ-сообщения, а не бизнес-команда.
Аналогично, ошибка коммита повторяет подтверждение offset без повторного
вызова бизнес-обработчика. Ожидание прерывается бюджетом shutdown.
После краха процесса возможна повторная доставка исходного сообщения.

## Остановка и наблюдаемость

По SIGINT/SIGTERM прекращаются приём новых HTTP/gRPC-запросов и чтение
новых команд. Текущие запросы и команды завершаются, пул позиции
дорабатывает очередь, затем закрываются Kafka, push и PostgreSQL.
В нормальном пути используется GracefulStop; Stop нужен только при
истечении общего SHUTDOWN_TIMEOUT.

Метрики: rpc.server.duration, rpc.client.duration, messaging.publish.duration,
tripgo.events.published, tripgo.commands.consumed (ok/duplicate/dlq),
tripgo.consumer.lag. Lag считывается по committed offsets реальной группы,
а не по размеру локального буфера.

W3C TraceContext передаётся через gRPC metadata и Kafka headers.
Producer создаёт publish-спан, consumer извлекает контекст и создаёт
consume-спан. Для команды с traceparent спаны создания поездки связаны
с отправителем. Сервис не читает собственный trip.events.v1:
это отдельный поток от входящих trip.commands.v1.

## Ручная проверка перед PR

В Console из tripgoctl connect отправьте docs/create-trip-command.json
в trip.commands.v1: key равен driver_id, заголовок content-type=application/json.
Для первого запуска используйте свободного водителя и новый command_id.

| Проверка | Ожидаемый результат |
|---|---|
| Валидная команда | Одна поездка и запись processed_commands |
| Та же команда ещё раз | Второй поездки нет, результат duplicate |
| Новый command_id с занятым водителем | Сообщение в DLQ |
| Битый JSON, затем валидная команда | DLQ и успешная обработка следующей команды |
| Завершение через HTTP и gRPC | Одинаковое состояние, событие в trip.events.v1 |
| Брокер остановлен при завершении | HTTP 200, поездка завершена, Error и error-метрика |
| Брокер возвращён | Consumer восстанавливает чтение |
| Ctrl+C | Корректная остановка без оставшихся горутин |

make test запускает unit-тесты с -race; для повторного запуска можно выполнить
go test -race -count=2 ./....
make test-integration проверяет реальный PostgreSQL и Kafka.
Тест Kafka создаёт изолированные временные топики и группу, затем удаляет
их; существующие сообщения учебных топиков не используются.

Для PR homework/04 → main приложите скриншот сообщения DLQ из Console.
Код и сгенерированные файлы должны быть в коммите; .env и .tripgo — нет.
