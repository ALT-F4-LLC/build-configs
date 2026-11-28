ensure-diesel:
  cargo install diesel_cli --no-default-features -F postgres

ensure-users: ensure-diesel
  cd services/users && diesel migration run --database-url postgres://arcstream:arcstream@localhost:5432/arcstream

ensure: ensure-users

up: ensure
  docker compose up --detach
  process-compose up --detached

ws-scale-test:
  process-compose up chat --detached
  k6 run services/chat/test/k6/chat-scale.js
  process-compose down
