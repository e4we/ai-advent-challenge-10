#!/bin/bash
set -e

# Тестирование всех 4 стратегий контекста на одном сценарии (10 сообщений — ТЗ на REST API).
# Маленькие параметры окна/компрессии позволяют увидеть, как каждая стратегия
# обрабатывает растущий контекст и помнит ли ранние требования.

# 1. Сборка бинаря
echo "Сборка agent.exe..."
go build -o agent.exe main.go
echo "Сборка завершена."

# 2. Создание директории для результатов
RESULTS_DIR="test-results"
rm -rf "$RESULTS_DIR"
mkdir -p "$RESULTS_DIR"

# 3. Функция запуска теста для одной стратегии
run_test() {
    local strategy=$1
    local db_path="$RESULTS_DIR/${strategy}.db"
    local output="$RESULTS_DIR/${strategy}.txt"
    local extra_env=$2      # доп. env vars (для summary)
    local extra_flags=$3    # доп. флаги

    echo ""
    echo "=== Тестирование стратегии: $strategy ==="

    # Формирование входных данных (10 сообщений + /context + /stats + /exit)
    {
        echo "Нужно разработать REST API сервис для управления задачами (todo-list) на Go с использованием PostgreSQL."
        echo "Каждая задача должна иметь поля: id, title, description, status (new/in_progress/done), priority (1-5), created_at."
        echo "Обязательна JWT-аутентификация. Токен содержит user_id и role (admin/user). Срок действия — 24 часа."
        echo "Нужны CRUD-эндпоинты: POST /tasks, GET /tasks, GET /tasks/{id}, PUT /tasks/{id}, DELETE /tasks/{id}."
        echo "Добавить фильтрацию задач по status и priority, пагинацию (limit/offset) и сортировку по created_at."
        echo "Логирование через structured logger (slog). Уровни: DEBUG для разработки, INFO для продакшена."
        echo "Написать Dockerfile для сборки (multi-stage) и docker-compose.yml с PostgreSQL и Redis."
        echo "Добавить кеширование списка задач в Redis с TTL 5 минут. Инвалидация при любом изменении задач."
        echo "Напомни, какую базу данных мы выбрали в самом начале и какие поля у задачи?"
        echo "Составь итоговый список всех технических требований, которые мы обсуждали."
        echo "/context"
        echo "/stats"
        echo "/exit"
    } | env AGENT_DB_PATH="$db_path" $extra_env \
        ./agent.exe -strategy "$strategy" -no-streaming -max-tokens 256 $extra_flags \
        > "$output" 2>&1

    echo "  → Результат: $output"
}

# 4. Запуск для каждой стратегии (последовательно — одна за другой)

# summary: compression ON, tail=3, chunk=3
run_test "summary" "AGENT_COMPRESSION=true AGENT_TAIL_SIZE=3 AGENT_CHUNK_SIZE=3" ""

# sliding_window: window=5
run_test "sliding_window" "" "-window-size 5"

# sticky_facts: window=5
run_test "sticky_facts" "" "-window-size 5"

# branching: дефолтные параметры (полная история)
run_test "branching" "" ""

# 5. Итоговый вывод
echo ""
echo "=== Тестирование завершено ==="
echo "Результаты в директории: $RESULTS_DIR/"
ls -la "$RESULTS_DIR/"
