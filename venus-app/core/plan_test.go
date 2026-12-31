package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlans(t *testing.T) {
	at := func(s string) time.Time {
		x, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	morning, evening := at("2027-01-05 10:00"), at("2027-01-05 20:00") // A Tuesday.
	for _, tc := range []struct {
		now  time.Time
		says map[string]string
	}{
		{morning, map[string]string{
			"remind me at 9:30 to call mom": "5 21:30 to call mom", "Hey Venus, can you remind me to call my mom at 9:30 PM?": "5 21:30 to call your mom", "Remind me at 9:30 a.m. to stretch.": "6 09:30 to stretch", "remind me at 9.30 to stretch": "5 21:30 to stretch",
			"remind me in 20 minutes to check the rice": "5 10:20 to check the rice", "remind me in twenty minutes to take my pills": "5 10:20 to take your pills", "in 20 minutes remind me to stretch": "5 10:20 to stretch", "remind me in an hour": "5 11:00 to ", "remind me to stretch in an hour and a half": "5 11:30 to stretch",
			"remind me in half an hour to move the car": "5 10:30 to move the car", "remind me in 2 hours that the oven is on": "5 12:00 that the oven is on", "remind me in 2 and a half hours to eat": "5 12:30 to eat", "remind me in a couple of hours to eat": "5 12:00 to eat", "remind me 45 minutes from now to eat": "5 10:45 to eat",
			"remind me tomorrow at 8 to take out the trash": "6 08:00 to take out the trash", "remind me tomorrow to buy milk": "6 09:00 to buy milk", "remind me tonight at 8 to call Sam": "5 20:00 to call Sam", "remind me at 8 tomorrow night to call Sam": "6 20:00 to call Sam", "remind me at noon to eat": "5 12:00 to eat", "remind me at midnight to sleep": "6 00:00 to sleep",
			"remind me on Friday at 3 about the dentist": "8 15:00 about the dentist", "remind me at 5 o'clock to leave": "5 17:00 to leave", "remind me at half past four to leave": "5 16:30 to leave", "remind me at quarter to 6 to leave": "5 17:45 to leave", "remind me at five thirty to leave": "5 17:30 to leave", "remind me at five thirty-five to leave": "5 17:35 to leave", "remind me at 17:15 to leave": "5 17:15 to leave", "remind me at 530 to leave": "5 17:30 to leave", "Remind me to do the laundry at 9:30, please.": "5 21:30 to do the laundry",
			"set a reminder for 9:30 to do the dishes": "5 21:30 to do the dishes", "set a reminder to do the dishes at 9:30": "5 21:30 to do the dishes", "don't let me forget to lock up at 11 pm": "5 23:00 to lock up", "remind us at 6 to leave": "5 18:00 to leave", "remind me at 9:30 to do this and that": "5 21:30 to do this and that",
			"wake me up at 7": "alarm 5 19:00", "wake me up tomorrow at 7": "alarm 6 07:00", "set an alarm for 7 am": "alarm 6 07:00", "set an alarm for 6:45 tomorrow": "alarm 6 18:45", "wake me up in 20 minutes": "alarm 5 10:20", "set an alarm every weekday at 7": "alarm 6 07:00 every62",
			"remind me every day at 8 to take my vitamins": "6 08:00 every127 to take your vitamins", "every Monday at 9 am remind me to do payroll": "11 09:00 every2 to do payroll", "remind me every night at 10 to lock the door": "5 22:00 every127 to lock the door",
			"remind me to call mom": "when?", "set a reminder": "when?", "set an alarm": "when?", "remind me at 9:30 to do that": "gemini", "remind me at 5 to eat and at 6 to leave": "gemini", "remind me every 20 minutes to drink": "gemini", "remind me at 8 am today to eat": "past", "remind me on the 14th at noon to pay rent": "gemini", "remind me on January 9th at 5 to eat": "gemini", "remind me the day after tomorrow at 5 to eat": "gemini", "remind me in 3 days at 5 to eat": "gemini", "remind me an hour before midnight to eat": "gemini", "remind me 10 minutes before 5 pm to leave": "gemini", "turn off the lights on the 14th at 9 pm": "",
			"remind me to call mom before dinner": "when?",
			"show the weather at 10":              "do 5 22:00 show the weather", "can you show me the weather at 10 pm?": "do 5 22:00 show me the weather", "at 10 show me the news": "do 5 22:00 show me the news", "at 9:30 tell me the news": "do 5 21:30 tell me the news", "turn off the lights at 11": "do 5 11:00 turn off the lights", "in 10 minutes turn off the TV": "do 5 10:10 turn off the TV", "turn off the TV in 10 minutes": "do 5 10:10 turn off the TV", "stop the music in half an hour": "do 5 10:30 stop the music",
			"play jazz at 7 pm": "do 5 19:00 play jazz", "put happy birthday on the board at 7": "do 5 19:00 put happy birthday on the board", "make the lights blue at 8 pm": "do 5 20:00 make the lights blue", "turn on the lights every day at 7 am": "do 6 07:00 every127 turn on the lights", "clear the board at 9 pm": "do 5 21:00 clear the board", "open Netflix at 8 tonight": "do 5 20:00 open Netflix", "turn the lights off tomorrow at 6 in the morning": "do 6 06:00 turn the lights off", "turn off the lights and the TV at 11 pm": "do 5 23:00 turn off the lights and the TV",
			// For now, or only questions.
			"what's the weather at 10?": "", "tell me the weather at 10": "", "tell me a joke at 11 pm": "do 5 23:00 tell me a joke", "show me the weather tomorrow": "", "show me the weather tonight": "", "put dinner at 7 on the board": "", "put on the board dinner at 7": "", "write on the board that dinner is at 7": "", "set a timer for 10 minutes": "", "set the volume at 10": "", "set the lights at 10": "", "turn the volume down to 10": "",
			"show me how to cook pasta in 10 minutes": "", "show me a recipe I can make in 20 minutes": "", "play Meet Me at Midnight": "", "play Eight Days a Week": "", "turn on light 2": "", "remind me what the capital of Peru is": "", "remind me how to boil an egg": "", "remind me of her name": "", "what time is it?": "", "set a 20 minute pasta timer": "", "how do I wake up at 6?": "", "don't turn off the lights at 11": "",
			"what happened at 9:30?": "", "show me that": "", "turn off the lights": "", "play some jazz": "", "is the store open at 9?": "", "make dinner at 7": "", "turn it up by 5": "", "start the timer in 5 minutes": "", "set the lights at 40%": "", "turn on the lights. Play jazz at 7": "", "add 5 minutes": "",
		}},
		{evening, map[string]string{
			"remind me at 9:30 to call mom": "5 21:30 to call mom", "remind me at 7:30 to eat": "6 07:30 to eat", "turn off the lights at 11": "do 5 23:00 turn off the lights", "turn off the lights at 1": "do 6 01:00 turn off the lights", "wake me up at 7": "alarm 6 07:00", "remind me tonight at 1 to sleep": "6 01:00 to sleep", "remind me this morning at 9 to eat": "past", "remind me on Tuesday at 7 pm to eat": "12 19:00 to eat", "remind me at 11:45 to sleep": "5 23:45 to sleep",
		}},
	} {
		for text, want := range tc.says {
			x, when, more, ok := planAsked(text, tc.now)
			got := ""
			switch {
			case !ok:
			case more:
				got = "gemini"
			case when == nil:
				got = "when?"
			case when.past:
				got = "past"
			default:
				got = when.at.Format("2 15:04")
				if when.days != 0 {
					got += fmt.Sprintf(" every%d", when.days)
				}
				switch {
				case x.Alarm:
					got = "alarm " + got
				case x.Do:
					got = "do " + got + " " + x.Text
				default:
					link := x.Link
					if link == "" {
						link = "to"
					}
					got += " " + link + " " + x.Text
				}
			}
			if got != want {
				t.Errorf("%q = %q, want %q", text, got, want)
			}
		}
	}
}

func planPanel(respond responder) *panel {
	room := newVirtualHome()
	return newPanel(panelConfig{wall: &demoWall{}, home: room, room: room, player: newPretendPlayer(), tv: newPretendTV(), respond: respond})
}

func wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("never: %s", what)
}

func only(t *testing.T, p *panel) plan {
	t.Helper()
	list := p.plans.snapshot()
	if len(list) != 1 {
		t.Fatalf("plans = %+v", list)
	}
	return list[0]
}

func TestPlanTalk(t *testing.T) {
	p := planPanel(nil)
	x := say(t, p, "remind me in 20 minutes to call my mom")
	if x.Answer != "I'll remind you in 20 minutes to call your mom." {
		t.Errorf("set = %q", x.Answer)
	}
	if x := say(t, p, "what are my reminders?"); !strings.Contains(x.Answer, "call your mom") {
		t.Errorf("list = %q", x.Answer)
	}
	if x := say(t, p, "show me my reminders"); x.To != "board" || !strings.Contains(strings.Join(x.Board, " "), "CALL") {
		t.Errorf("show = %+v", x)
	}
	if x := say(t, p, "never mind"); x.Answer != "Okay, cancelled." || len(p.plans.snapshot()) != 0 {
		t.Errorf("never mind = %q", x.Answer)
	}
	say(t, p, "remind me to stretch")
	if x := say(t, p, "tomorrow at 9:15 AM"); x.Answer != "I'll remind you tomorrow at 9:15 AM to stretch." {
		t.Errorf("answered when = %q", x.Answer)
	}
	if x := say(t, p, "no, 10:30 AM tomorrow"); x.Answer != "I'll remind you tomorrow at 10:30 AM to stretch." {
		t.Errorf("changed = %q", x.Answer)
	}
	if x := say(t, p, "I meant PM"); x.Answer != "I'll remind you tomorrow at 10:30 PM to stretch." {
		t.Errorf("PM = %q", x.Answer)
	}
	only(t, p)
	say(t, p, "set an alarm for 7 am")
	if x := say(t, p, "cancel my 10:30 reminder"); !strings.HasPrefix(x.Answer, "Cancelled: stretch") {
		t.Errorf("cancel = %q", x.Answer)
	}
	if x := say(t, p, "cancel my alarm"); !strings.HasPrefix(x.Answer, "Cancelled: alarm") || len(p.plans.snapshot()) != 0 {
		t.Errorf("cancel alarm = %q", x.Answer)
	}
	if x := say(t, p, "cancel all my reminders"); x.Answer != "No reminders are set." {
		t.Errorf("cancel none = %q", x.Answer)
	}
	if x := say(t, p, "unlock the front door at 9 pm"); !strings.HasPrefix(x.Answer, "ERROR") || len(p.plans.snapshot()) != 0 {
		t.Errorf("door = %q", x.Answer)
	}
}

func TestPlansComeUp(t *testing.T) {
	p := planPanel(func(context.Context, []message) (string, error) { return "Here is the news.", nil })
	say(t, p, "remind me in 20 minutes to call my mom")
	now := time.Now()
	p.comeUp(now)
	if only(t, p).Done {
		t.Fatal("too early")
	}
	p.comeUp(now.Add(21 * time.Minute))
	if x := only(t, p); !x.Done || x.Say != "Reminder: call your mom." || !p.plans.ringing() {
		t.Errorf("came up = %+v", x)
	}
	wait(t, "a reminder on the board", func() bool {
		lines, _ := p.board.ours()
		return strings.Contains(strings.Join(lines, " "), "CALL YOUR MOM")
	})
	if x := say(t, p, "snooze for 5 minutes"); x.Answer != "I'll remind you in 5 minutes to call your mom." || only(t, p).Done {
		t.Errorf("snooze = %q", x.Answer)
	}
	p.comeUp(now.Add(30 * time.Minute))
	if x := say(t, p, "okay stop"); x.Answer != "Okay." || p.plans.ringing() || len(p.plans.snapshot()) != 0 {
		t.Errorf("stop = %q", x.Answer)
	}

	// Requests go through the same rules as when they are spoken.
	if x := say(t, p, "turn on the lights in 10 minutes"); x.Answer != "Okay, I'll turn on the lights in 10 minutes." {
		t.Errorf("lights later = %q", x.Answer)
	}
	list, _ := p.home.lights(context.Background())
	if levelsOf(list) != "0 0 0 0" {
		t.Errorf("already = %s", levelsOf(list))
	}
	p.comeUp(now.Add(11 * time.Minute))
	wait(t, "lights on", func() bool {
		list, _ := p.home.lights(context.Background())
		return levelsOf(list) == "100 100 100 100"
	})
	wait(t, "nothing left", func() bool { return len(p.plans.snapshot()) == 0 })
	say(t, p, "in 10 minutes tell me the news")
	p.comeUp(now.Add(11 * time.Minute))
	wait(t, "the news", func() bool { l := p.plans.snapshot(); return len(l) == 1 && l[0].Done && l[0].Say != "" })
	p.comeUp(time.Now().Add(ringFor + time.Minute))
	if len(p.plans.snapshot()) != 0 {
		t.Error("done plans stay")
	}

	// Every day.
	say(t, p, "remind me every day at 8 am to stretch")
	first := only(t, p)
	p.comeUp(first.At.Add(time.Second))
	list2 := p.plans.snapshot()
	if len(list2) != 2 || !list2[1].At.Equal(nextDay(first.At, first.At.Add(time.Second), 127)) && !list2[0].At.Equal(nextDay(first.At, first.At.Add(time.Second), 127)) {
		t.Errorf("repeat = %+v", list2)
	}
}

func TestPlansSurvive(t *testing.T) {
	dir := t.TempDir()
	open := func() *panel { return newPanel(panelConfig{plansDir: dir, home: newVirtualHome(), wall: &demoWall{}}) }
	p := open()
	say(t, p, "remind me in 2 hours to eat")
	say(t, p, "turn off the lights in 1 hour")
	if p.plans.file != filepath.Join(dir, "reminders.json") {
		t.Errorf("file = %q", p.plans.file)
	}
	p = open()
	if l := p.plans.snapshot(); len(l) != 2 || l[1].Text != "eat" {
		t.Fatalf("after a restart = %+v", l)
	}
	// Core was off. A late reminder still helps, but lights going off would surprise.
	p.comeUp(time.Now().Add(5 * time.Hour))
	var said []string
	for _, x := range p.plans.snapshot() {
		said = append(said, x.Say)
	}
	all := strings.Join(said, " ")
	if !strings.Contains(all, "when I was off: eat") || !strings.Contains(all, "so I didn't turn off the lights") {
		t.Errorf("late = %q", all)
	}
}

func TestPlansFromGemini(t *testing.T) {
	reply := ""
	p := planPanel(func(context.Context, []message) (string, error) { return reply, nil })
	day := time.Now().AddDate(0, 0, 2)
	reply = "REMIND: " + day.Format("2006-01-02") + " 17:00 | eat\nREMIND: " + day.Format("2006-01-02") + " 18:00 | leave | EVERY DAY"
	if x := say(t, p, "remind me at 5 to eat and at 6 to leave, the day after tomorrow"); !strings.Contains(x.Answer, "at 5 PM to eat.") || !strings.Contains(x.Answer, "every day at 6 PM to leave.") {
		t.Errorf("two = %q", x.Answer)
	}
	reply = "LATER: " + day.Format("2006-01-02") + " 17:00 | unlock the front door"
	if x := say(t, p, "I'd love the door open when I get home at 5 that day"); len(p.plans.snapshot()) != 2 {
		t.Errorf("door = %q", x.Answer)
	}
	reply = "REMIND: 2020-01-01 10:00 | eat"
	if x := say(t, p, "nudge me about food at that time"); x.Answer != asPast.Error() || len(p.plans.snapshot()) != 2 {
		t.Errorf("past = %q", x.Answer)
	}
	say(t, p, "remind me in 10 minutes to flip the chicken")
	reply = "TIMER: ADD 5 minutes chicken"
	if x := say(t, p, "add 5 minutes to the chicken"); !strings.HasPrefix(x.Answer, "Okay, flip the chicken is now ") {
		t.Errorf("add = %q", x.Answer)
	}
	reply = "TIMER: CANCEL chicken"
	if x := say(t, p, "I turned the chicken already"); !strings.HasPrefix(x.Answer, "Cancelled: flip the chicken") {
		t.Errorf("cancel chicken = %q", x.Answer)
	}
	reply = "REMIND: CANCEL eat"
	if x := say(t, p, "I don't need the food one any more"); !strings.HasPrefix(x.Answer, "Cancelled: eat") {
		t.Errorf("cancel = %q", x.Answer)
	}
}
