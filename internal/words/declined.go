package words

// DeclinedIn is a connection's line, in lang, once its person said no to the request for it: the word the apps have for a no.
// English for a language planque doesn't speak.
func DeclinedIn(lang string) string {
	if s, ok := declined[lang]; ok {
		return s
	}
	return declined["en"]
}

var declined = map[string]string{
	"en": "Declined",
	"de": "Abgelehnt",
	"fr": "Refusé",
	"es": "Rechazado",
	"it": "Rifiutato",
	"pt": "Recusado",
	"nl": "Afgewezen",
	"pl": "Odrzucono",
	"ar": "تم الرفض",
	"az": "Rədd edildi",
	"bg": "Отказано",
	"bn": "প্রত্যাখ্যাত",
	"ca": "Rebutjat",
	"cs": "Odmítnuto",
	"dv": "ދެކޮޅު ހެދިފައި",
	"dz": "ངོས་ལེན་མ་འབད",
	"el": "Απορρίφθηκε",
	"et": "Tagasi lükatud",
	"he": "נדחה",
	"hr": "Odbijeno",
	"hu": "Elutasítva",
	"hy": "Մերժված է",
	"id": "Ditolak",
	"ja": "辞退",
	"ka": "უარყოფილია",
	"km": "បានបដិសេធ",
	"ko": "거부됨",
	"lo": "ປະຕິເສດແລ້ວ",
	"lt": "Atsisakyta",
	"lv": "Noraidīts",
	"mk": "Одбиено",
	"mn": "Татгалзсан",
	"ne": "अस्वीकृत",
	"ro": "Refuzat",
	"si": "ප්‍රතික්ෂේප කරන ලදී",
	"sk": "Odmietnuté",
	"sl": "Zavrnjeno",
	"sq": "Refuzuar",
	"sr": "Odbijeno",
	"ta": "நிராகரிக்கப்பட்டது",
	"tg": "Рад карда шуд",
	"th": "ปฏิเสธแล้ว",
	"tr": "Reddedildi",
	"vi": "Đã từ chối",
	"zh": "已拒絕",
}
