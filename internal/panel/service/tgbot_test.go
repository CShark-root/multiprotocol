package service

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"panel/internal/panel/store"
	"panel/internal/panel/telegram"
)

// htmlOK проверяет, что теги в тексте закрыты: иначе Telegram отвергнет сообщение.
func htmlOK(t *testing.T, name, text string) {
	t.Helper()
	d := xml.NewDecoder(strings.NewReader("<r>" + text + "</r>"))
	d.Strict = true
	for {
		_, err := d.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("%s: broken HTML: %v\n%s", name, err, text)
		}
	}
}

func TestBotClaimAfterSettingsChangeAndRestart(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "panel.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { st.Close() }()
	newBot := func() *Bot {
		return NewBot(BotDeps{Notifier: NewNotifier(st, NewEvents(st), t.TempDir(), "test", slog.Default()), Store: st})
	}
	b := newBot()
	original := TelegramSettings{ChatID: 42, Token: "123456789:AAEabcdefghijklmnopqrstuvwxyz0123456789", Control: true}
	save := func(s TelegramSettings) {
		t.Helper()
		if _, err := b.d.Notifier.Save(ctx, 0, s); err != nil {
			t.Fatal(err)
		}
	}
	var update telegram.Update
	if err := json.Unmarshal([]byte(`{"update_id":7,"callback_query":{"id":"a","message":{"chat":{"id":42}},"data":"x:1:30"}}`), &update); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		if ok, err := b.claimUpdate(ctx, original, update); err != nil || ok != want {
			t.Fatalf("allowed=%v want=%v err=%v", ok, want, err)
		}
	}
	save(original)
	check(true)
	check(false)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	st = reopened
	b = newBot()
	check(false)
	update.Callback.ID = "b"
	for _, s := range []TelegramSettings{{ChatID: 42}, {ChatID: 43, Control: true}, {ChatID: 42, Control: true, Token: "987654321:AAEabcdefghijklmnopqrstuvwxyz0123456789"}} {
		save(s)
		check(false)
	}
	save(original)
	check(true)
}

func TestBotKeepsUserSpeedPolicy(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.CreateUser(ctx, store.UserFields{Name: "phone", Enabled: true, SpeedLimitMbps: 20, QuotaAction: "throttle", ThrottledSpeedMbps: 2, SubHidden: []int64{7}}, "token", "uuid", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	changes := 0
	b := NewBot(BotDeps{Store: st, Users: NewUsers(st, func() { changes++ })})
	id := itoa64(u.ID)
	for _, data := range []string{"t:" + id, "L:" + id + ":50", "L:" + id + ":bad", "L:" + id, "L:" + id + ":8589934592"} {
		b.act(ctx, nil, TelegramSettings{}, &data)
	}
	got, err := st.GetUser(ctx, u.ID)
	if err != nil || got.Enabled || changes != 2 || got.TrafficLimit != 50<<30 || got.SpeedLimitMbps != 20 || got.QuotaAction != "throttle" || got.ThrottledSpeedMbps != 2 || got.InSubscription(7) {
		t.Fatal("bot edit lost the user's settings", err)
	}
}

func TestBotScreens(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ev := NewEvents(st)
	users := NewUsers(st, nil)
	exp := time.Now().AddDate(0, 0, 2)
	u, err := users.Create(ctx, 0, UserInput{Name: "user1", Note: "заметка <&>", Enabled: true, TrafficLimit: 10 << 30, ResetPeriod: "month", ExpireAt: &exp})
	if err != nil {
		t.Fatal(err)
	}
	st.AddTraffic(ctx, map[int64]int64{u.ID: 9500 << 20, 0: 3 << 30}, time.Now())
	b := NewBot(BotDeps{Notifier: NewNotifier(st, ev, t.TempDir(), "test.example", log), Users: users, Store: st,
		Billing: NewBilling(st, ev, log), SubBase: "https://x/sub/", Log: log})
	b.d.Inbounds, b.d.Routing = &Inbounds{}, &Routing{}
	_, menu := b.mainScreen(ctx)
	b.d.Inbounds, b.d.Routing = nil, nil
	if menu[2][0].Text != "🔌 Подключения" || menu[2][1].Text != "🗺️ Маршруты" || menu[len(menu)-1][0].Text != "⚠️ Ошибки" {
		t.Fatal("inconsistent main menu labels")
	}

	id := itoa64(u.ID)
	for _, data := range []string{"m", "u:a:0", "u:on:0", "u:w:0", "u:off:0", "c:" + id, "l:" + id, "d:" + id,
		"sv", "tr:1", "tr:7", "tr:30", "am", "mt", "rc", "rb", "up", "nw"} {
		text, kb := b.screen(ctx, data)
		htmlOK(t, data, text)
		for _, row := range kb {
			for _, k := range row {
				if len(k.Data) > 64 {
					t.Fatalf("%s: callback data too long: %q", data, k.Data)
				}
			}
		}
	}
	if text, _ := b.screen(ctx, "m"); !strings.Contains(text, "user1: доступ кончится через 2 дня") {
		t.Fatalf("main screen must warn about the expiry:\n%s", text)
	}
	if text, _ := b.screen(ctx, "c:"+id); !strings.Contains(text, "▰▰▰▰▰▰▰▰▰") || !strings.Contains(text, "заметка &lt;&amp;&gt;") {
		t.Fatalf("card must show the traffic bar:\n%s", text)
	}

	if text, kb := b.screen(ctx, "u:on:0"); !strings.Contains(text, "1 из 1") || len(kb) == 0 || kb[0][0].Text != "🔄 Обновить" {
		t.Fatalf("the user list must stay unfiltered and start with refresh:\n%s\n%+v", text, kb)
	}

	// Мастер: имя текстом → лимит → срок.
	b.onText(ctx, "/new")
	if text, _ := b.onText(ctx, "user two"); !strings.Contains(text, "без пробелов") {
		t.Fatalf("a name with a space must be asked again:\n%s", text)
	}
	text, _ := b.onText(ctx, "user2")
	htmlOK(t, "nl", text)
	data := "nl:50"
	b.act(ctx, telegram.New("1:x"), TelegramSettings{}, &data)
	if data != "nt" || b.wiz.limit != 50<<30 {
		t.Fatalf("limit step: %q %+v", data, b.wiz)
	}
	// Поиск по части имени открывает карточку.
	if text, _ := b.onText(ctx, "USER1"); !strings.Contains(text, "Трафик") {
		t.Fatalf("search must open the card:\n%s", text)
	}
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }
