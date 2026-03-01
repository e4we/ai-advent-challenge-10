package strategy

import (
	"context"
	"fmt"

	"github.com/anthropics/anthropic-sdk-go"

	"ai-advent-challenge-10/internal/history"
)

// Branch описывает одну ветку диалога.
type Branch struct {
	ID            int64
	Name          string
	CheckpointIdx int                      // кол-во сообщений в prefix (из messages table)
	Messages      []anthropic.MessageParam // сообщения после checkpoint
}

// Branching реализует стратегию ветвления диалога.
type Branching struct {
	branches      map[string]*Branch
	currentBranch string // пустая строка = нет checkpoint, работаем как обычно
	checkpointIdx int    // кол-во сообщений в prefix
	hasCheckpoint bool
	store         *history.Store
}

// NewBranching создаёт стратегию ветвления.
func NewBranching() *Branching {
	return &Branching{
		branches: make(map[string]*Branch),
	}
}

func (b *Branching) Name() string { return "branching" }

// LoadState загружает ветки из БД.
func (b *Branching) LoadState(store *history.Store) error {
	b.store = store
	if store == nil {
		return nil
	}

	records, err := store.LoadBranches()
	if err != nil {
		return err
	}

	for _, rec := range records {
		br := &Branch{
			ID:            rec.ID,
			Name:          rec.Name,
			CheckpointIdx: rec.CheckpointIdx,
		}
		b.branches[rec.Name] = br
		b.checkpointIdx = rec.CheckpointIdx
		b.hasCheckpoint = true
	}

	// Устанавливаем текущую ветку: main если есть, иначе первую
	if _, ok := b.branches["main"]; ok {
		b.currentBranch = "main"
	} else if len(records) > 0 {
		b.currentBranch = records[0].Name
	}

	return nil
}

// LoadMessages загружает историю для текущего состояния.
func (b *Branching) LoadMessages(store *history.Store) ([]anthropic.MessageParam, error) {
	if store == nil {
		return nil, nil
	}

	// Нет checkpoint — загружаем всё из основной таблицы
	if !b.hasCheckpoint {
		return store.LoadAll()
	}

	// Загружаем prefix
	prefix, err := store.LoadFirst(b.checkpointIdx)
	if err != nil {
		return nil, err
	}

	if b.currentBranch == "" {
		return prefix, nil
	}

	br, ok := b.branches[b.currentBranch]
	if !ok {
		return prefix, nil
	}

	// Загружаем сообщения ветки
	branchMsgs, err := store.LoadBranchMessages(br.ID)
	if err != nil {
		return nil, err
	}
	br.Messages = branchMsgs

	return append(prefix, branchMsgs...), nil
}

// PrepareMessages возвращает историю без изменений.
func (b *Branching) PrepareMessages(h []anthropic.MessageParam) []anthropic.MessageParam {
	return h
}

func (b *Branching) PrepareSystemExtra() string { return "" }

// AfterResponse возвращает историю без изменений.
func (b *Branching) AfterResponse(_ context.Context, _ anthropic.Client, _ AfterResponseConfig, h []anthropic.MessageParam) []anthropic.MessageParam {
	return h
}

// Clear очищает ветки из памяти и БД.
func (b *Branching) Clear(store *history.Store) error {
	b.branches = make(map[string]*Branch)
	b.currentBranch = ""
	b.checkpointIdx = 0
	b.hasCheckpoint = false
	if store != nil {
		return store.ClearBranches()
	}
	return nil
}

// StrategyInfo возвращает информацию о текущем состоянии веток.
func (b *Branching) StrategyInfo() StrategyDisplayInfo {
	extra := []string{}
	if b.hasCheckpoint {
		extra = append(extra, fmt.Sprintf("Checkpoint: %d сообщений в prefix", b.checkpointIdx))
	}
	return StrategyDisplayInfo{
		Name:        "branching",
		BranchName:  b.currentBranch,
		BranchCount: len(b.branches),
		ExtraLines:  extra,
	}
}

// ShouldPersistToBranch возвращает (branchID, true) если нужно сохранять в branch_messages.
func (b *Branching) ShouldPersistToBranch() (int64, bool) {
	if !b.hasCheckpoint || b.currentBranch == "" {
		return 0, false
	}
	br, ok := b.branches[b.currentBranch]
	if !ok {
		return 0, false
	}
	return br.ID, true
}

// DoCheckpoint создаёт checkpoint в текущей позиции и авто-создаёт ветку "main".
func (b *Branching) DoCheckpoint(name string, historyLen int, store *history.Store) error {
	if name == "" {
		name = fmt.Sprintf("cp-%d", len(b.branches)+1)
	}

	b.checkpointIdx = historyLen
	b.hasCheckpoint = true

	// Создаём главную ветку "main" если ещё нет
	if _, exists := b.branches["main"]; !exists {
		id, err := b.createBranchInDB("main", historyLen, store)
		if err != nil {
			return err
		}
		b.branches["main"] = &Branch{
			ID:            id,
			Name:          "main",
			CheckpointIdx: historyLen,
		}
		b.currentBranch = "main"
	} else {
		// Обновляем checkpoint_idx для всех существующих веток
		b.checkpointIdx = historyLen
	}

	return nil
}

// DoBranch создаёт новую ветку от текущего checkpoint.
func (b *Branching) DoBranch(name string, store *history.Store) error {
	if !b.hasCheckpoint {
		return fmt.Errorf("сначала создайте checkpoint с помощью /checkpoint")
	}
	if _, exists := b.branches[name]; exists {
		return fmt.Errorf("ветка %q уже существует", name)
	}

	id, err := b.createBranchInDB(name, b.checkpointIdx, store)
	if err != nil {
		return err
	}

	b.branches[name] = &Branch{
		ID:            id,
		Name:          name,
		CheckpointIdx: b.checkpointIdx,
		Messages:      []anthropic.MessageParam{},
	}
	b.currentBranch = name
	return nil
}

// GetBranches возвращает список имён веток и текущую ветку.
func (b *Branching) GetBranches() ([]string, string) {
	names := make([]string, 0, len(b.branches))
	for name := range b.branches {
		names = append(names, name)
	}
	return names, b.currentBranch
}

// DoCheckout переключается на указанную ветку и возвращает новую историю.
func (b *Branching) DoCheckout(name string, store *history.Store) ([]anthropic.MessageParam, error) {
	br, ok := b.branches[name]
	if !ok {
		return nil, fmt.Errorf("ветка %q не найдена", name)
	}

	b.currentBranch = name

	if store == nil {
		return append([]anthropic.MessageParam{}, br.Messages...), nil
	}

	// Загружаем prefix из основной таблицы
	prefix, err := store.LoadFirst(b.checkpointIdx)
	if err != nil {
		return nil, err
	}

	// Загружаем сообщения ветки из БД
	branchMsgs, err := store.LoadBranchMessages(br.ID)
	if err != nil {
		return nil, err
	}
	br.Messages = branchMsgs

	return append(prefix, branchMsgs...), nil
}

// createBranchInDB создаёт запись ветки в БД (или возвращает ID существующей).
func (b *Branching) createBranchInDB(name string, checkpointIdx int, store *history.Store) (int64, error) {
	if store == nil {
		// Без персистенции используем монотонный ID
		return int64(len(b.branches) + 1), nil
	}
	return store.CreateBranch(name, checkpointIdx)
}
