package words

// MoneyMode is the line under a connection's tools, where one of them moves money: whether it's real. It's part of what the
// person signs.
type MoneyMode struct {
	Real, Test string
	Unknown    string // it can't be told yet, a key not given yet among it: said as real
}

// MoneyModeIn is lang's, or English for a language planque doesn't speak.
func MoneyModeIn(lang string) MoneyMode {
	if m, ok := moneyModes[lang]; ok {
		return m
	}
	return moneyModes["en"]
}

var moneyModes = map[string]MoneyMode{
	"en": {"This is real money.", "This is test money: nobody is charged or paid.", "It isn't known yet whether this is real money: take it as real."},
	"de": {"Das ist echtes Geld.", "Das ist Testgeld: Niemand wird belastet oder bezahlt.", "Ob das echtes Geld ist, steht noch nicht fest: Geh davon aus, dass es echt ist."},
	"fr": {"C'est de l'argent réel.", "C'est de l'argent de test : personne n'est débité ni payé.", "On ne sait pas encore si c'est de l'argent réel : considérez qu'il l'est."},
	"es": {"Es dinero real.", "Es dinero de prueba: no se cobra ni se paga a nadie.", "Aún no se sabe si es dinero real: tómalo como real."},
	"it": {"È denaro reale.", "È denaro di prova: nessuno viene addebitato o pagato.", "Non si sa ancora se è denaro reale: consideralo reale."},
	"pt": {"É dinheiro real.", "É dinheiro de teste: ninguém é cobrado nem pago.", "Ainda não se sabe se é dinheiro real: considere-o real."},
	"nl": {"Dit is echt geld.", "Dit is testgeld: niemand betaalt of wordt betaald.", "Het is nog niet bekend of dit echt geld is: ga ervan uit dat het echt is."},
	"pl": {"To prawdziwe pieniądze.", "To pieniądze testowe: nikt nie zostanie obciążony i nikomu nic nie zostanie wypłacone.", "Nie wiadomo jeszcze, czy to prawdziwe pieniądze: traktuj je jak prawdziwe."},
	"ar": {"هذه أموال حقيقية.", "هذه أموال تجريبية: لن يُخصم من أحد ولن يُدفع لأحد.", "لا يُعرف بعد ما إذا كانت هذه أموالًا حقيقية: اعتبرها حقيقية."},
	"az": {"Bu, real puldur.", "Bu, sınaq puludur: heç kimdən pul tutulmur və heç kimə ödənilmir.", "Bunun real pul olub-olmadığı hələ bilinmir: real sayın."},
	"bg": {"Това са истински пари.", "Това са тестови пари: никой не се таксува и на никого не се плаща.", "Още не се знае дали това са истински пари: приемете ги за истински."},
	"bn": {"এটি আসল টাকা।", "এটি পরীক্ষার টাকা: কারও কাছ থেকে টাকা কাটা হয় না, কাউকে দেওয়াও হয় না।", "এটি আসল টাকা কি না এখনও জানা যায়নি: আসল বলেই ধরে নিন।"},
	"ca": {"Són diners reals.", "Són diners de prova: no es cobra ni es paga a ningú.", "Encara no se sap si són diners reals: considera'ls reals."},
	"cs": {"Jsou to skutečné peníze.", "Jsou to testovací peníze: nikomu se nic nestrhne ani nevyplatí.", "Zatím se neví, zda jde o skutečné peníze: berte je jako skutečné."},
	"dv": {"މިއީ ހަގީގީ ފައިސާއެވެ.", "މިއީ ޓެސްޓު ފައިސާއެވެ: އެއްވެސް މީހެއްގެ އަތުން ފައިސާއެއް ނުނެގޭނެއެވެ، އަދި އެއްވެސް މީހަކަށް ފައިސާއެއް ނުދެވޭނެއެވެ.", "މިއީ ހަގީގީ ފައިސާއެއްކަން އަދި ނޭނގެއެވެ: ހަގީގީ ފައިސާގެ ގޮތުގައި ބަލާށެވެ."},
	"dz": {"འདི་ དངུལ་ངོ་མ་ཨིན།", "འདི་ བརྟག་དཔྱད་ཀྱི་དངུལ་ཨིན: མི་ག་ལས་ཡང་ དངུལ་མི་ལེན་ དེ་ལས་ མི་ག་ལུ་ཡང་ མི་སྤྲོད།", "འདི་ དངུལ་ངོ་མ་ཨིན་ན་མེན་ན་ ད་ལྟོ་ མ་ཤེས: ངོ་མ་སྦེ་ བརྩི།"},
	"el": {"Είναι πραγματικά χρήματα.", "Είναι δοκιμαστικά χρήματα: κανείς δεν χρεώνεται ούτε πληρώνεται.", "Δεν είναι ακόμη γνωστό αν είναι πραγματικά χρήματα: θεωρήστε τα πραγματικά."},
	"et": {"See on päris raha.", "See on testraha: kelleltki ei võeta ega kellelegi maksta midagi.", "Pole veel teada, kas see on päris raha: arvesta, et on."},
	"he": {"זה כסף אמיתי.", "זה כסף לבדיקה: אף אחד לא מחויב ואף אחד לא מקבל תשלום.", "עדיין לא ידוע אם זה כסף אמיתי: יש להתייחס אליו כאמיתי."},
	"hr": {"Ovo je pravi novac.", "Ovo je testni novac: nikome se ništa ne naplaćuje niti isplaćuje.", "Još se ne zna je li ovo pravi novac: smatrajte ga pravim."},
	"hu": {"Ez valódi pénz.", "Ez tesztpénz: senkit sem terhelnek meg, és senki sem kap kifizetést.", "Még nem tudni, hogy ez valódi pénz-e: tekintsd valódinak."},
	"hy": {"Սա իրական գումար է։", "Սա փորձնական գումար է․ ոչ մեկից չի գանձվում և ոչ մեկին չի վճարվում։", "Դեռ հայտնի չէ՝ սա իրական գումար է, թե ոչ․ համարեք իրական։"},
	"id": {"Ini uang sungguhan.", "Ini uang uji coba: tidak ada yang ditagih atau dibayar.", "Belum diketahui apakah ini uang sungguhan: anggaplah sungguhan."},
	"ja": {"これは本物のお金です。", "これはテスト用のお金です。誰にも請求や支払いは発生しません。", "本物のお金かどうかはまだわかりません。本物として扱ってください。"},
	"ka": {"ეს ნამდვილი ფულია.", "ეს სატესტო ფულია: არავის არაფერი ჩამოეჭრება და არავის არაფერი გადაეხდება.", "ჯერ უცნობია, ეს ნამდვილი ფულია თუ არა: ჩათვალეთ ნამდვილად."},
	"km": {"នេះជាលុយពិត។", "នេះជាលុយសាកល្បង៖ គ្មាននរណាត្រូវបានកាត់លុយ ឬទទួលលុយទេ។", "មិនទាន់ដឹងថានេះជាលុយពិតឬអត់ទេ៖ សូមចាត់ទុកថាជាលុយពិត។"},
	"ko": {"실제 돈입니다.", "테스트용 돈입니다. 아무에게도 청구되거나 지급되지 않습니다.", "실제 돈인지 아직 알 수 없습니다. 실제 돈으로 여기세요."},
	"lo": {"ນີ້ແມ່ນເງິນແທ້.", "ນີ້ແມ່ນເງິນທົດລອງ: ບໍ່ມີໃຜຖືກຕັດເງິນ ຫຼືໄດ້ຮັບເງິນ.", "ຍັງບໍ່ຮູ້ວ່ານີ້ແມ່ນເງິນແທ້ຫຼືບໍ່: ໃຫ້ຖືວ່າເປັນເງິນແທ້."},
	"lt": {"Tai tikri pinigai.", "Tai bandomieji pinigai: niekam nieko nenuskaičiuojama ir neišmokama.", "Dar nežinoma, ar tai tikri pinigai: laikykite juos tikrais."},
	"lv": {"Tā ir īsta nauda.", "Tā ir testa nauda: nevienam nekas netiek ne iekasēts, ne izmaksāts.", "Vēl nav zināms, vai tā ir īsta nauda: uzskatiet to par īstu."},
	"mk": {"Ова се вистински пари.", "Ова се тест-пари: никому не му се наплаќа ниту исплаќа.", "Сѐ уште не се знае дали се вистински пари: сметајте ги за вистински."},
	"mn": {"Энэ бол жинхэнэ мөнгө.", "Энэ бол туршилтын мөнгө: хэнээс ч мөнгө авахгүй, хэнд ч төлөхгүй.", "Энэ жинхэнэ мөнгө эсэх нь хараахан мэдэгдээгүй: жинхэнэ гэж үзээрэй."},
	"ne": {"यो वास्तविक पैसा हो।", "यो परीक्षणको पैसा हो: कसैबाट पैसा काटिँदैन, कसैलाई तिरिँदैन पनि।", "यो वास्तविक पैसा हो कि होइन अझै थाहा छैन: वास्तविक नै मान्नुहोस्।"},
	"ro": {"Sunt bani reali.", "Sunt bani de test: nimeni nu este taxat și nimeni nu este plătit.", "Încă nu se știe dacă sunt bani reali: considerați-i reali."},
	"si": {"මේවා සැබෑ මුදල් ය.", "මේවා පරීක්ෂණ මුදල් ය: කිසිවෙකුගෙන් අය කරන්නේ හෝ කිසිවෙකුට ගෙවන්නේ නැත.", "මේවා සැබෑ මුදල් දැයි තවම නොදනී: සැබෑ ලෙස සලකන්න."},
	"sk": {"Sú to skutočné peniaze.", "Sú to testovacie peniaze: nikomu sa nič nestrhne ani nevyplatí.", "Zatiaľ sa nevie, či ide o skutočné peniaze: berte ich ako skutočné."},
	"sl": {"To je pravi denar.", "To je testni denar: nikomur se nič ne zaračuna ali izplača.", "Še ni znano, ali je to pravi denar: štejte ga za pravega."},
	"sq": {"Këto janë para të vërteta.", "Këto janë para prove: askush nuk tarifohet dhe askush nuk paguhet.", "Nuk dihet ende nëse janë para të vërteta: merrini si të vërteta."},
	"sr": {"Ovo je pravi novac.", "Ovo je probni novac: nikome se ništa ne naplaćuje niti isplaćuje.", "Još se ne zna da li je ovo pravi novac: smatrajte ga pravim."},
	"ta": {"இது உண்மையான பணம்.", "இது சோதனைப் பணம்: யாரிடமிருந்தும் பணம் எடுக்கப்படாது, யாருக்கும் வழங்கப்படாது.", "இது உண்மையான பணமா என்பது இன்னும் தெரியவில்லை: உண்மையானதாகவே கருதுங்கள்."},
	"tg": {"Ин пули воқеӣ аст.", "Ин пули санҷишӣ аст: аз касе пул гирифта намешавад ва ба касе пардохт намешавад.", "Ҳоло маълум нест, ки ин пули воқеӣ аст ё не: онро воқеӣ ҳисоб кунед."},
	"th": {"นี่คือเงินจริง", "นี่คือเงินทดสอบ: ไม่มีใครถูกเรียกเก็บเงินหรือได้รับเงิน", "ยังไม่ทราบว่านี่คือเงินจริงหรือไม่: ให้ถือว่าเป็นเงินจริง"},
	"tr": {"Bu gerçek para.", "Bu test parası: kimseden para çekilmez, kimseye ödeme yapılmaz.", "Bunun gerçek para olup olmadığı henüz bilinmiyor: gerçek kabul edin."},
	"vi": {"Đây là tiền thật.", "Đây là tiền thử nghiệm: không ai bị trừ tiền hay được trả tiền.", "Chưa biết đây có phải tiền thật hay không: hãy coi là tiền thật."},
	"zh": {"這是真錢。", "這是測試用的錢：不會向任何人收款或付款。", "目前還不知道這是不是真錢：請當作真錢。"},
}
