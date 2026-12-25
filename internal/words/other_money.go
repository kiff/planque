package words

// OtherMoneyIn is what a person reads, in lang, when they give a connection a key for the other kind of money than the one it
// has: a live key for a test one, or the other way. English for a language planque doesn't speak.
func OtherMoneyIn(lang string) string {
	if s, ok := otherMoney[lang]; ok {
		return s
	}
	return otherMoney["en"]
}

var otherMoney = map[string]string{
	"en": "This key and the one here aren't for the same money: one is for real money, the other for test money. The one here stays. For this key, ask Coach for a new connection.",
	"de": "Dieser Schlüssel und der vorhandene sind nicht für dasselbe Geld: Der eine ist für echtes Geld, der andere für Testgeld. Der vorhandene bleibt. Bitte Coach für diesen Schlüssel um eine neue Verbindung.",
	"fr": "Cette clé et celle qui est en place ne concernent pas le même argent : l'une est pour l'argent réel, l'autre pour l'argent de test. Celle en place reste. Pour cette clé, demandez à Coach une nouvelle connexion.",
	"es": "Esta clave y la que ya está no son para el mismo dinero: una es para dinero real y la otra para dinero de prueba. La que ya está se queda. Para esta clave, pide a Coach una conexión nueva.",
	"it": "Questa chiave e quella già presente non sono per lo stesso denaro: una è per denaro reale, l'altra per denaro di prova. Quella presente resta. Per questa chiave, chiedi a Coach una nuova connessione.",
	"pt": "Esta chave e a que já está cá não são para o mesmo dinheiro: uma é para dinheiro real, a outra para dinheiro de teste. A que já está fica. Para esta chave, peça ao Coach uma nova ligação.",
	"nl": "Deze sleutel en de huidige zijn niet voor hetzelfde geld: de ene is voor echt geld, de andere voor testgeld. De huidige blijft. Vraag Coach voor deze sleutel om een nieuwe verbinding.",
	"pl": "Ten klucz i obecny nie dotyczą tych samych pieniędzy: jeden jest do prawdziwych pieniędzy, drugi do testowych. Obecny zostaje. Dla tego klucza poproś Coacha o nowe połączenie.",
	"ar": "هذا المفتاح والمفتاح الموجود ليسا لنوع الأموال نفسه: أحدهما لأموال حقيقية والآخر لأموال تجريبية. يبقى المفتاح الموجود كما هو. لاستخدام هذا المفتاح، اطلب من Coach اتصالًا جديدًا.",
	"az": "Bu açar və mövcud açar eyni pul üçün deyil: biri real pul, digəri sınaq pulu üçündür. Mövcud olan qalır. Bu açar üçün Coach-dan yeni bağlantı istəyin.",
	"bg": "Този ключ и наличният не са за едни и същи пари: единият е за истински пари, другият за тестови. Наличният остава. За този ключ поискайте от Coach нова връзка.",
	"bn": "এই কী আর এখানে থাকা কী একই টাকার জন্য নয়: একটি আসল টাকার, অন্যটি পরীক্ষার টাকার। এখানকার কী-টিই থাকছে। এই কী-এর জন্য Coach-কে নতুন সংযোগ করতে বলুন।",
	"ca": "Aquesta clau i la que ja hi ha no són per als mateixos diners: una és per a diners reals i l'altra per a diners de prova. La que ja hi ha es queda. Per a aquesta clau, demana a Coach una connexió nova.",
	"cs": "Tento klíč a ten stávající nejsou pro stejné peníze: jeden je pro skutečné peníze, druhý pro testovací. Stávající zůstává. Pro tento klíč požádejte Coache o nové připojení.",
	"dv": "މި ތަޅުދަނޑިއާއި މިހާރު އޮތް ތަޅުދަނޑި އެއްވައްތަރެއްގެ ފައިސާއަކަށް ނޫނެވެ: އެކަތި ހަގީގީ ފައިސާއަށް، އަނެއް އެތި ޓެސްޓު ފައިސާއަށެވެ. މިހާރު އޮތް އެތި އޮންނާނެއެވެ. މި ތަޅުދަނޑިއަށްޓަކައި Coach ކައިރިން އައު ގުޅުމަކަށް އެދޭށެވެ.",
	"dz": "ལྡེ་མིག་འདི་དང་ ད་ལྟོ་ཡོད་མི་ལྡེ་མིག་གཉིས་ དངུལ་གཅིག་པའི་དོན་ལུ་མེན: གཅིག་ དངུལ་ངོ་མའི་དོན་ལུ་དང་ གཅིག་ བརྟག་དཔྱད་ཀྱི་དངུལ་གྱི་དོན་ལུ་ཨིན། ད་ལྟོ་ཡོད་མི་འདི་ སྡོད་འོང་། ལྡེ་མིག་འདིའི་དོན་ལུ་ Coach ལུ་ མཐུད་ལམ་གསརཔ་ཅིག་ ཞུ།",
	"el": "Αυτό το κλειδί και το υπάρχον δεν είναι για τα ίδια χρήματα: το ένα είναι για πραγματικά χρήματα, το άλλο για δοκιμαστικά. Το υπάρχον παραμένει. Για αυτό το κλειδί, ζητήστε από τον Coach μια νέα σύνδεση.",
	"et": "See võti ja praegune pole sama raha jaoks: üks on päris raha, teine testraha jaoks. Praegune jääb alles. Selle võtme jaoks palu Coachilt uut ühendust.",
	"he": "המפתח הזה והמפתח הקיים אינם לאותו סוג כסף: אחד לכסף אמיתי והשני לכסף לבדיקה. המפתח הקיים נשאר. למפתח הזה, יש לבקש מ-Coach חיבור חדש.",
	"hr": "Ovaj ključ i postojeći nisu za isti novac: jedan je za pravi novac, drugi za testni. Postojeći ostaje. Za ovaj ključ zatražite od Coacha novu vezu.",
	"hu": "Ez a kulcs és a meglévő nem ugyanahhoz a pénzhez való: az egyik valódi pénzhez, a másik tesztpénzhez. A meglévő marad. Ehhez a kulcshoz kérj új kapcsolatot Coachtól.",
	"hy": "Այս բանալին և առկա բանալին նույն գումարի համար չեն․ մեկն իրական գումարի համար է, մյուսը՝ փորձնական։ Առկա բանալին մնում է։ Այս բանալու համար Coach-ից նոր կապ խնդրեք։",
	"id": "Kunci ini dan kunci yang sudah ada bukan untuk uang yang sama: satu untuk uang sungguhan, satunya untuk uang uji coba. Kunci yang sudah ada tetap dipakai. Untuk kunci ini, minta sambungan baru ke Coach.",
	"ja": "このキーと今あるキーは、対象のお金が違います。一方は本物のお金用、もう一方はテスト用です。今あるキーはそのまま残ります。このキーを使うには、Coachに新しい接続を頼んでください。",
	"ka": "ეს გასაღები და არსებული ერთი და იმავე ფულისთვის არ არის: ერთი ნამდვილი ფულისთვისაა, მეორე სატესტოსთვის. არსებული რჩება. ამ გასაღებისთვის Coach-ს ახალი კავშირი სთხოვეთ.",
	"km": "សោនេះ និងសោដែលមានស្រាប់ មិនមែនសម្រាប់លុយតែមួយទេ៖ មួយសម្រាប់លុយពិត មួយទៀតសម្រាប់លុយសាកល្បង។ សោដែលមានស្រាប់នៅដដែល។ សម្រាប់សោនេះ សូមសុំ Coach ឱ្យបង្កើតការតភ្ជាប់ថ្មី។",
	"ko": "이 키와 지금 있는 키는 같은 돈에 쓰는 것이 아닙니다. 하나는 실제 돈용이고 다른 하나는 테스트용입니다. 지금 있는 키는 그대로 유지됩니다. 이 키를 쓰려면 Coach에게 새 연결을 요청하세요.",
	"lo": "ກະແຈນີ້ກັບກະແຈທີ່ມີຢູ່ແລ້ວບໍ່ແມ່ນສຳລັບເງິນອັນດຽວກັນ: ອັນໜຶ່ງສຳລັບເງິນແທ້ ອີກອັນໜຶ່ງສຳລັບເງິນທົດລອງ. ກະແຈທີ່ມີຢູ່ຍັງຄົງຢູ່. ສຳລັບກະແຈນີ້ ໃຫ້ຂໍການເຊື່ອມຕໍ່ໃໝ່ຈາກ Coach.",
	"lt": "Šis raktas ir esamas skirti ne tiems patiems pinigams: vienas tikriems, kitas bandomiesiems. Esamas lieka. Šiam raktui paprašykite Coach naujo ryšio.",
	"lv": "Šī atslēga un esošā nav vienai un tai pašai naudai: viena ir īstai naudai, otra testa naudai. Esošā paliek. Šai atslēgai palūdziet Coach jaunu savienojumu.",
	"mk": "Овој клуч и постојниот не се за исти пари: едниот е за вистински пари, другиот за тест-пари. Постојниот останува. За овој клуч побарајте нова врска од Coach.",
	"mn": "Энэ түлхүүр болон одоо байгаа түлхүүр өөр өөр мөнгөнд зориулагдсан: нэг нь жинхэнэ мөнгөнд, нөгөө нь туршилтын мөнгөнд. Одоо байгаа нь хэвээр үлдэнэ. Энэ түлхүүрт зориулж Coach-оос шинэ холболт хүсээрэй.",
	"ne": "यो कुञ्जी र यहाँ भएको कुञ्जी एउटै पैसाका लागि होइनन्: एउटा वास्तविक पैसाका लागि, अर्को परीक्षणको पैसाका लागि हो। यहाँ भएको कुञ्जी रहन्छ। यो कुञ्जीका लागि Coach सँग नयाँ जडान माग्नुहोस्।",
	"ro": "Această cheie și cea existentă nu sunt pentru aceiași bani: una este pentru bani reali, cealaltă pentru bani de test. Cea existentă rămâne. Pentru această cheie, cereți-i lui Coach o conexiune nouă.",
	"si": "මෙම යතුර සහ දැනට ඇති යතුර එකම මුදල් සඳහා නොවේ: එකක් සැබෑ මුදල් සඳහා ය, අනෙක පරීක්ෂණ මුදල් සඳහා ය. දැනට ඇති යතුර එලෙසම පවතී. මෙම යතුර සඳහා Coach ගෙන් නව සම්බන්ධතාවක් ඉල්ලන්න.",
	"sk": "Tento kľúč a ten súčasný nie sú pre rovnaké peniaze: jeden je pre skutočné peniaze, druhý pre testovacie. Súčasný zostáva. Pre tento kľúč požiadajte Coacha o nové pripojenie.",
	"sl": "Ta ključ in obstoječi nista za isti denar: eden je za pravi denar, drugi za testnega. Obstoječi ostane. Za ta ključ prosite Coacha za novo povezavo.",
	"sq": "Ky çelës dhe ai ekzistues nuk janë për të njëjtat para: njëri është për para të vërteta, tjetri për para prove. Ai ekzistues mbetet. Për këtë çelës, kërkojini Coach-it një lidhje të re.",
	"sr": "Ovaj ključ i postojeći nisu za isti novac: jedan je za pravi novac, drugi za probni. Postojeći ostaje. Za ovaj ključ zatražite od Coacha novu vezu.",
	"ta": "இந்தச் சாவியும் ஏற்கனவே உள்ள சாவியும் ஒரே பணத்துக்கானவை அல்ல: ஒன்று உண்மையான பணத்துக்கு, மற்றொன்று சோதனைப் பணத்துக்கு. ஏற்கனவே உள்ளது அப்படியே இருக்கும். இந்தச் சாவிக்கு Coach-இடம் புதிய இணைப்பைக் கேளுங்கள்.",
	"tg": "Ин калид ва калиди мавҷуда барои як пул нестанд: яке барои пули воқеӣ, дигаре барои пули санҷишӣ аст. Калиди мавҷуда мемонад. Барои ин калид аз Coach пайвасти нав пурсед.",
	"th": "คีย์นี้กับคีย์ที่มีอยู่ไม่ได้ใช้กับเงินแบบเดียวกัน: คีย์หนึ่งสำหรับเงินจริง อีกคีย์สำหรับเงินทดสอบ คีย์ที่มีอยู่จะยังคงอยู่ หากต้องการใช้คีย์นี้ โปรดขอการเชื่อมต่อใหม่จาก Coach",
	"tr": "Bu anahtar ile mevcut anahtar aynı para için değil: biri gerçek para, diğeri test parası için. Mevcut olan kalıyor. Bu anahtar için Coach'tan yeni bir bağlantı isteyin.",
	"vi": "Khóa này và khóa đang có không dùng cho cùng một loại tiền: một khóa cho tiền thật, khóa kia cho tiền thử nghiệm. Khóa đang có vẫn được giữ. Để dùng khóa này, hãy nhờ Coach tạo kết nối mới.",
	"zh": "這把金鑰和現有的金鑰不是用於同一種錢：一把用於真錢，另一把用於測試用的錢。現有的金鑰會保留。若要使用這把金鑰，請向 Coach 要求建立新的連線。",
}
