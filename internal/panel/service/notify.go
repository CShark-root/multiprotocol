package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"panel/internal/panel/backup"
	"panel/internal/panel/store"
	"panel/internal/panel/telegram"
	"panel/internal/panel/validate"
)

const telegramKey = "telegram"

// TelegramSettings: the bot, the chat it writes to, which events it
// reports, and the daily encrypted backup.
type TelegramSettings struct {
	Token          string    `json:"token"` // never sent back to the UI
	ChatID         int64     `json:"chatId"`
	ChatName       string    `json:"chatName"`
	Events         []string  `json:"events"`
	DailyBackup    bool      `json:"dailyBackup"`
	Control        bool      `json:"control"`        // the bot answers with a management menu
	BackupPassword string    `json:"backupPassword"` // never sent back
	LastBackup     time.Time `json:"lastBackup"`
	LastError      string    `json:"lastError"`
}

// notifyAlias: событие → переключатель, которым оно включается.
var notifyAlias = map[string]string{
	EventUserThrottled: EventUserLimited,
	EventWarpRecovered: EventWarpRestarted,
	EventCoresUpdated:  EventCoreUp,
	EventCoresRollback: EventCoreDown,
	EventNodeDown:      EventCoreDown,
	EventNodeUp:        EventCoreUp,
}

// NotifyEvents are the event types a bot can report, in display order.
var NotifyEvents = []string{
	EventUserDevice,
	EventCoreDown, EventCoreUp, EventUserLimited, EventUserExpired, EventUserRestored,
	EventLogin, EventLoginFailed, EventLoginThrottle, EventCertIssued, EventCertFailed,
	EventGeoFailed, EventHopFailed, EventAmneziaDown, EventAmneziaUp, EventWarpRestarted,
}

var defaultNotify = []string{EventCoreDown, EventCoreUp, EventUserLimited, EventUserExpired, EventLogin, EventLoginThrottle, EventCertFailed, EventGeoFailed, EventHopFailed, EventAmneziaDown, EventAmneziaUp, EventWarpRestarted}

// Notifier sends events to Telegram and the daily backup.
type Notifier struct {
	// Accessed only by the single runEvents worker.
	repeats  map[[32]byte]botRepeat
	pending  chan store.Event
	skipped  atomic.Uint64
	store    *store.Store
	dataDir  string
	host     string // shown in messages, to tell servers apart
	log      *slog.Logger
	mu       sync.Mutex
	backupMu sync.Mutex
	events   *Events
}

func NewNotifier(st *store.Store, events *Events, dataDir, host string, log *slog.Logger) *Notifier {
	n := &Notifier{events: events, store: st, dataDir: dataDir, host: host, log: log}
	n.pending = make(chan store.Event, 256)
	events.Listen(n.enqueue)
	return n
}

func (n *Notifier) Get(ctx context.Context) TelegramSettings {
	s, _ := n.Load(ctx)
	return s
}

func (n *Notifier) Load(ctx context.Context) (TelegramSettings, error) {
	var s TelegramSettings
	ok, err := n.store.GetSetting(ctx, telegramKey, &s)
	if err != nil {
		return TelegramSettings{}, err
	}
	if !ok {
		s.Events = slices.Clone(defaultNotify)
	}
	return s, nil
}

// Save stores the settings; empty token or backup password keep the saved
// ones.
func (n *Notifier) Save(ctx context.Context, adminID int64, in TelegramSettings) (TelegramSettings, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	cur, err := n.Load(ctx)
	if err != nil {
		return cur, err
	}
	if in.ChatID == 0 {
		in.ChatID, in.ChatName = cur.ChatID, cur.ChatName
	}
	in.Token = strings.TrimSpace(in.Token)
	if in.Token == "" {
		in.Token = cur.Token
	}
	if in.Token != "" && !telegram.ValidToken(in.Token) {
		return cur, validate.Fail("token", "a token from @BotFather looks like 123456789:AAE…")
	}
	if in.BackupPassword == "" {
		in.BackupPassword = cur.BackupPassword
	}
	if (in.Control || in.DailyBackup) && !n.ready(in) {
		return cur, validate.Fail("chatId", "save the token and find the chat first")
	}
	if in.Control && in.ChatID < 0 {
		return cur, validate.Fail("chatId", "management requires a private chat")
	}
	if (in.DailyBackup || in.BackupPassword != "") && len(in.BackupPassword) < 8 {
		return cur, validate.Fail("backupPassword", "at least 8 characters: Telegram copies are encrypted with it")
	}
	var evs []string
	for _, e := range in.Events {
		if slices.Contains(NotifyEvents, e) && !slices.Contains(evs, e) {
			evs = append(evs, e)
		}
	}
	in.Events = evs
	if sameBackupTarget(in, cur) {
		in.LastBackup, in.LastError = cur.LastBackup, cur.LastError
	} else {
		in.LastBackup, in.LastError = time.Time{}, ""
	}
	if err := n.store.SetSetting(ctx, telegramKey, in); err != nil {
		return cur, err
	}
	writeAudit(ctx, n.store, time.Now(), adminID, "telegram.update", "telegram", 0, map[string]any{"events": len(evs), "dailyBackup": in.DailyBackup})
	return in, nil
}

// FindChat learns the chat id from the newest message to the bot.
func (n *Notifier) FindChat(ctx context.Context, token string) (*telegram.Chat, error) {
	if token == "" {
		token = n.Get(ctx).Token
	}
	if !telegram.ValidToken(token) {
		return nil, validate.Fail("token", "enter the bot token first")
	}
	return telegram.New(token).FindChat(ctx)
}

func (n *Notifier) ready(s TelegramSettings) bool { return s.Token != "" && s.ChatID != 0 }

func (n *Notifier) send(ctx context.Context, s TelegramSettings, text string) error {
	return telegram.New(s.Token).Send(ctx, s.ChatID, "<b>"+esc(n.host)+"</b>\n"+esc(text))
}

// Test sends a test message.
func (n *Notifier) Test(ctx context.Context) error {
	s := n.Get(ctx)
	if !n.ready(s) {
		return validate.Fail("chatId", "save the token and find the chat first")
	}
	return n.send(ctx, s, "✅ Уведомления работают.")
}

func (n *Notifier) enqueue(e store.Event) {
	select {
	case n.pending <- e:
	default:
		n.skipped.Add(1)
	}
}

func (n *Notifier) runEvents(ctx context.Context) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case e := <-n.pending:
			if count := n.skipped.Swap(0); count > 0 {
				n.log.Warn("telegram notification queue full", "skipped", count)
			}
			n.onEvent(ctx, e)
		}
	}
}

func (n *Notifier) onEvent(parent context.Context, e store.Event) {
	switch e.Type {
	case EventCoreUp, EventNodeUp, EventWarpRecovered, EventAmneziaUp, EventCertIssued, EventCoresUpdated, EventGeoUpdated:
		// A new outage following a recovery needs a fresh notification,
		// even if the recovery notification itself is disabled.
		clear(n.repeats)
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	s := n.Get(ctx)
	// Парные события включаются тем же переключателем, что и основное.
	typ := e.Type
	if v, ok := notifyAlias[typ]; ok {
		typ = v
	}
	// Напоминания об оплате админ включил сам, задав дату, — шлём всегда.
	if typ == EventBillingDue {
		typ = ""
	}
	if !n.ready(s) || (typ != "" && !slices.Contains(s.Events, typ)) {
		return
	}
	name := ""
	if v, ok := e.Data["name"].(string); ok {
		name = v
	} else if e.UserID > 0 {
		if u, err := n.store.GetUser(ctx, e.UserID); err == nil {
			name = u.Name
		}
	}
	text := "<b>" + esc(n.host) + "</b>\n" + esc(eventText(e, name))
	var kb telegram.Keyboard
	if s.Control && s.ChatID > 0 {
		kb = eventButtons(e)
	}
	if err := n.sendNotice(ctx, telegram.New(s.Token), s, e.Type, text, kb, time.Now()); err != nil {
		n.log.Warn("telegram notification", "err", err)
	}
}

type botRepeat struct {
	id      int64
	count   int
	expires time.Time
}

type noticeSender interface {
	SendMenu(context.Context, int64, string, telegram.Keyboard) (int64, error)
	EditMenu(context.Context, int64, int64, string, telegram.Keyboard) error
}

func (n *Notifier) sendNotice(ctx context.Context, bot noticeSender, s TelegramSettings, typ, text string, kb telegram.Keyboard, now time.Time) error {
	switch typ {
	case EventCoreDown, EventCoresRollback, EventNodeDown, EventWarpRestarted, EventHopFailed, EventAmneziaDown, EventCertFailed, EventGeoFailed:
	default:
		_, err := bot.SendMenu(ctx, s.ChatID, text, kb)
		return err
	}
	if n.repeats == nil {
		n.repeats = make(map[[32]byte]botRepeat)
	}
	for k, old := range n.repeats {
		if !now.Before(old.expires) {
			delete(n.repeats, k)
		}
	}
	key := botStamp([]any{s.Token, s.ChatID, typ, text, kb})
	if old, ok := n.repeats[key]; ok {
		old.count++
		update := fmt.Sprintf("%s\n\nПовторений — %d · %s", text, old.count, now.Local().Format("15:04:05"))
		if err := bot.EditMenu(ctx, s.ChatID, old.id, update, kb); err == nil {
			n.repeats[key] = old
			return nil
		}
		// The message may have been deleted. Recreate it once.
		delete(n.repeats, key)
	}
	id, err := bot.SendMenu(ctx, s.ChatID, text, kb)
	if err == nil && id > 0 && len(n.repeats) < 128 {
		n.repeats[key] = botRepeat{id: id, expires: now.Add(5 * time.Minute)}
	}
	return err
}

// eventButtons — кнопки под уведомлением, чтобы сразу отреагировать
// (работают, когда включено управление через бота).
func eventButtons(e store.Event) telegram.Keyboard {
	nb := func(text, data string) telegram.Button { return btn(text, notifyPrefix+data) }
	uid := strconv.FormatInt(e.UserID, 10)
	switch e.Type {
	case EventUserDevice:
		return telegram.Keyboard{{nb("👤 Открыть пользователя", "c:"+uid)}}
	case EventUserLimited, EventUserThrottled:
		return telegram.Keyboard{{nb("↺ Сбросить трафик", "r:"+uid), nb("📦 Лимит", "l:"+uid)}, {nb("👤 Открыть", "c:"+uid)}}
	case EventUserExpired:
		return telegram.Keyboard{{nb("+30 дней", "x:"+uid+":30"), nb("+90 дней", "x:"+uid+":90")}, {nb("👤 Открыть", "c:"+uid)}}
	case EventCoreDown, EventCoresRollback:
		return telegram.Keyboard{{nb("⚙️ Перезапустить ядра", "rc"), nb("🛠 Обслуживание", "mt")}, {nb("⚠️ Ошибки", "err:all")}}
	case EventWarpRestarted:
		return telegram.Keyboard{{nb("🌐 Проверить WARP", "wc"), nb("🗺️ Маршруты", "rt:0")}}
	case EventNodeDown, EventBillingDue:
		return telegram.Keyboard{{nb("🌍 Серверы", "sv")}}
	}
	return nil
}

func str(d map[string]any, k string) string {
	if v, ok := d[k]; ok {
		return fmt.Sprint(v)
	}
	return ""
}

// eventText is the message for an event, in Russian (the panel's audience).
func eventText(e store.Event, name string) string {
	d := e.Data
	switch e.Type {
	case EventUserDevice:
		text := "Новое устройство у пользователя " + name + " · " + str(d, "device")
		if d["over"] == true {
			text += "\nПревышен мягкий лимит устройств: " + str(d, "count") + " из " + str(d, "limit") + ". Доступ сохранён."
		}
		return text
	case EventCoreDown:
		return "⚠️ Ядро " + str(d, "core") + " остановилось: " + e.Message
	case EventCoreUp:
		return "✅ Ядро " + str(d, "core") + " снова работает"
	case EventUserThrottled:
		return "🐢 " + name + ": трафик закончился, скорость ограничена до " + str(d, "speedMbps") + " Мбит/с до сброса"
	case EventUserLimited:
		return "⛔ " + name + ": закончился трафик, доступ приостановлен"
	case EventUserExpired:
		return "⌛ " + name + ": истёк срок доступа"
	case EventUserRestored:
		return "✅ " + name + ": доступ снова работает"
	case EventLogin:
		return "🔑 Вход в панель: " + str(d, "admin") + " с " + str(d, "ip")
	case EventLoginFailed:
		return "❗ Неудачный вход как «" + str(d, "username") + "» с " + str(d, "ip")
	case EventLoginThrottle:
		return "🚫 Подбор пароля с " + str(d, "ip") + " — вход временно заблокирован"
	case EventCertIssued:
		return "🔒 Сертификат " + str(d, "domain") + " выпущен, действует до " + str(d, "until")
	case EventCertFailed:
		return "⚠️ Не удалось получить сертификат " + str(d, "domain") + ": " + str(d, "error")
	case EventGeoFailed:
		return "⚠️ Не обновились гео-базы: " + str(d, "error")
	case EventHopFailed:
		return "⚠️ Port hopping не включён: " + str(d, "error")
	case EventAmneziaDown:
		return "⚠️ Контейнер Amnezia " + str(d, "container") + " остановился: " + e.Message
	case EventWarpRestarted:
		if ep := str(d, "endpoint"); ep != "" {
			return "🔄 WARP не отвечал — переключаю на " + ep + ": " + e.Message
		}
		return "🔄 WARP не отвечал — Xray перезапущен: " + e.Message
	case EventBillingDue:
		return billingText(d)
	case EventNodeDown:
		return "⚠️ Сервер «" + str(d, "node") + "» не выходит на связь"
	case EventNodeUp:
		return "✅ Сервер «" + str(d, "node") + "» снова на связи"
	case EventCoresUpdated:
		return "⬆️ " + str(d, "core") + " обновлён: " + str(d, "from") + " → " + str(d, "to")
	case EventCoresRollback:
		return "↩️ " + str(d, "core") + " " + str(d, "to") + " не запустился — возвращена " + str(d, "from")
	case EventWarpRecovered:
		return "✅ WARP снова работает (" + str(d, "endpoint") + ", перерыв " + str(d, "minutes") + " мин)"
	case EventAmneziaUp:
		return "✅ Контейнер Amnezia " + str(d, "container") + " снова работает"
	}
	return e.Type
}

// BackupNow sends an encrypted backup to the chat.
func (n *Notifier) BackupNow(ctx context.Context) error {
	return n.backupNow(ctx, false)
}

func sameBackupTarget(a, b TelegramSettings) bool {
	return a.Token == b.Token && a.ChatID == b.ChatID && a.BackupPassword == b.BackupPassword
}

func (n *Notifier) backupNow(ctx context.Context, scheduled bool) error {
	if !n.backupMu.TryLock() {
		return store.ErrConflict
	}
	defer n.backupMu.Unlock()
	s, err := n.Load(ctx)
	if err != nil {
		return err
	}
	if scheduled && (!s.DailyBackup || time.Since(s.LastBackup) < 23*time.Hour) {
		return nil
	}
	if !n.ready(s) {
		return validate.Fail("chatId", "save the token and find the chat first")
	}
	if len(s.BackupPassword) < 8 {
		return validate.Fail("backupPassword", "set a backup password first")
	}
	err = n.deliverBackup(ctx, s, scheduled)
	statusCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	n.mu.Lock()
	cur, readErr := n.Load(statusCtx)
	if readErr == nil && sameBackupTarget(cur, s) {
		cur.LastError = ""
		if err != nil {
			cur.LastError = err.Error()
		} else {
			cur.LastBackup = time.Now().UTC()
		}
		readErr = n.store.SetSetting(statusCtx, telegramKey, cur)
	}
	n.mu.Unlock()
	if err != nil {
		n.events.Add(statusCtx, "backup.failed", "warn", 0, "Telegram backup failed", nil)
	} else {
		n.events.Add(statusCtx, "backup.sent", "info", 0, "Telegram backup sent", nil)
	}
	return errors.Join(err, readErr)
}

func (n *Notifier) deliverBackup(ctx context.Context, s TelegramSettings, scheduled bool) error {
	var buf bytes.Buffer
	if err := backup.Write(ctx, n.store, n.dataDir, &buf); err != nil {
		return err
	}
	enc, err := backup.Encrypt(buf.Bytes(), s.BackupPassword)
	if err == nil {
		cur, loadErr := n.Load(ctx)
		if loadErr != nil {
			return loadErr
		}
		if !sameBackupTarget(cur, s) || (scheduled && !cur.DailyBackup) {
			return store.ErrConflict
		}
		name := strings.TrimSuffix(backup.Name(time.Now()), ".tar.gz") + ".mpbk"
		caption := "🗄 Резервная копия (зашифрована паролем копий). Восстановление: panel restore -data-dir /var/lib/panel " + name
		err = telegram.New(s.Token).SendFile(ctx, s.ChatID, name, enc, caption)
	}
	return err
}

// Run sends the daily backup when it is due (checked hourly).
func (n *Notifier) Run(ctx context.Context) {
	var workers sync.WaitGroup
	workers.Go(func() { n.runEvents(ctx) })
	defer workers.Wait()
	t := time.NewTimer(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		t.Reset(time.Hour)
		if err := n.backupNow(ctx, true); err != nil {
			n.log.Warn("telegram backup", "err", err)
		}
	}
}
