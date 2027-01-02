package tokens

import "testing"

// The same few sentences in six languages, and a function as a provider is sent it. tokens is what
// OpenAI's o200k_base makes of each: counted with tiktoken 0.14.0 (Python, encoding o200k_base) on
// 2026-12-31, off the device, and kept here, since the tests have no tokenizer either.
var samples = []struct {
	name, text string
	tokens     int
}{
	{"German", "Du bist ein Sprachassistent in der Küche. Antworte kurz und freundlich, höchstens zwei Sätze. " +
		"Wenn jemand nach dem Wetter fragt, nenne zuerst die Temperatur und dann, ob es heute noch regnet. " +
		"Schalte das Licht nur ein, wenn ausdrücklich darum gebeten wird, und frage nach, wenn der Raum nicht " +
		"genannt wurde.", 70},
	{"English", "You are a voice assistant on a smart speaker in the kitchen. Answer briefly and in a friendly " +
		"way, in two sentences at most. When somebody asks about the weather, give the temperature first and " +
		"then whether it will rain today. Turn a light on only when asked to, and ask which room is meant when " +
		"none was named.", 66},
	{"French", "Tu es un assistant vocal dans la cuisine. Réponds brièvement et aimablement, en deux phrases au " +
		"plus. Quand quelqu'un demande la météo, donne d'abord la température, puis dis s'il va encore pleuvoir " +
		"aujourd'hui. N'allume la lumière que si on te le demande, et demande de quelle pièce il s'agit si elle " +
		"n'a pas été nommée.", 79},
	{"Russian", "Ты голосовой помощник на кухне. Отвечай коротко и дружелюбно, не больше двух предложений. " +
		"Когда спрашивают о погоде, сначала назови температуру, а потом скажи, будет ли сегодня дождь. " +
		"Включай свет только по просьбе и уточняй, о какой комнате идёт речь, если её не назвали.", 75},
	{"Chinese", "你是厨房里的语音助手。回答要简短友好，最多两句话。有人问天气时，先说气温，再说今天还会不会下雨。" +
		"只有在明确要求时才开灯，如果没有说是哪个房间，就先问清楚。", 58},
	{"Japanese", "あなたは台所にある音声アシスタントです。短く親しみやすく、二文以内で答えてください。" +
		"天気を聞かれたら、まず気温を伝え、そのあと今日これから雨が降るかどうかを伝えます。" +
		"照明は頼まれたときだけつけ、部屋が指定されていなければどの部屋か確認してください。", 94},
	{"a function", `{"description":"Sets the volume of a media player. Use it when somebody asks for the music ` +
		`to be louder or quieter in a room.","name":"script__set_volume","parameters":{"properties":{"area":` +
		`{"description":"The room, as it is named in the house","type":"string"},"volume_level":{"description":` +
		`"The volume in percent","maximum":100,"minimum":0,"type":"integer"}},"required":["volume_level"],` +
		`"type":"object"},"type":"function"}`, 97},
}

// The estimate is never more than 3 % under what the tokenizer counts, and never more than 40 % over.
// Passages this short are the hard case: the Japanese one is a token under (93 for 94), the Chinese one
// even, the English one 35 % over (89 for 66).
func TestAboutAgainstTheTokenizer(t *testing.T) {
	for _, c := range samples {
		got := About(c.text)
		if 100*got < 97*c.tokens || 100*got > 140*c.tokens {
			t.Errorf("%s: about %d tokens, the tokenizer counts %d", c.name, got, c.tokens)
		}
	}
}

func TestAbout(t *testing.T) {
	for _, c := range []struct {
		text string
		want int
	}{
		{"", 0},
		{"a", 1},
		{"abcdefg", 2},      // seven at 1/3.5 each
		{"abcdefgh", 3},     // rounded up
		{"äöüжщэё", 2},      // characters, not bytes
		{"語語語語", 3},         // four at 0.75 each
		{"語語語語語", 4},        // rounded up
		{"\u2e7f\u2e80", 2}, // the last before the wide ones, and the first of them
	} {
		if got := About(c.text); got != c.want {
			t.Errorf("About(%q) = %d, want %d", c.text, got, c.want)
		}
	}
}
