package words

// NotYourSignInIn is what a person reads, in lang, when they approve a connection that lets a taf change things through a
// sign-in or key that somebody else on their account gave. English for a language planque doesn't speak.
func NotYourSignInIn(lang string) string {
	if s, ok := notYourSignIn[lang]; ok {
		return s
	}
	return notYourSignIn["en"]
}

var notYourSignIn = map[string]string{
	"en": "This lets a taf change things through someone else's sign-in on your account, so only they can approve it. To use your own, ask Coach for a new connection. Nothing was approved.",
	"de": "Damit könnte ein taf über die Anmeldung einer anderen Person in deinem Konto etwas ändern. Das kann nur sie genehmigen. Für deine eigene bitte Coach um eine neue Verbindung. Es wurde nichts genehmigt.",
	"fr": "Cela permettrait à un taf de modifier des choses avec la connexion d'une autre personne de votre compte : elle seule peut l'approuver. Pour utiliser la vôtre, demandez à Coach une nouvelle connexion. Rien n'a été approuvé.",
	"es": "Esto permitiría a un taf cambiar cosas con el inicio de sesión de otra persona de tu cuenta, así que solo ella puede aprobarlo. Para usar el tuyo, pide a Coach una conexión nueva. No se aprobó nada.",
	"it": "Così un taf potrebbe modificare cose con l'accesso di un'altra persona del tuo account: solo lei può approvarlo. Per usare il tuo, chiedi a Coach una nuova connessione. Non è stato approvato nulla.",
	"pt": "Isto permitiria a um taf alterar coisas com o início de sessão de outra pessoa da sua conta, por isso só ela o pode aprovar. Para usar o seu, peça ao Coach uma nova ligação. Nada foi aprovado.",
	"nl": "Hiermee kan een taf dingen wijzigen via de aanmelding van iemand anders in je account. Alleen diegene kan dit goedkeuren. Vraag Coach om een nieuwe verbinding om je eigen aanmelding te gebruiken. Er is niets goedgekeurd.",
	"pl": "To pozwoliłoby tafowi zmieniać rzeczy przez logowanie innej osoby z Twojego konta, więc tylko ona może to zatwierdzić. Aby użyć własnego, poproś Coacha o nowe połączenie. Niczego nie zatwierdzono.",
	"ar": "يتيح هذا لـ taf إجراء تغييرات عبر تسجيل دخول شخص آخر في حسابك، لذا لا يمكن لغيره الموافقة عليه. لاستخدام تسجيل دخولك، اطلب من Coach اتصالًا جديدًا. لم تتم الموافقة على أي شيء.",
	"az": "Bu, taf-a hesabınızdakı başqa birinin girişi ilə nəyisə dəyişməyə imkan verir, ona görə bunu yalnız həmin şəxs təsdiqləyə bilər. Öz girişinizi istifadə etmək üçün Coach-dan yeni bağlantı istəyin. Heç nə təsdiqlənmədi.",
	"bg": "Това позволява на taf да променя неща чрез вписването на друг човек от акаунта ви, затова само той може да го одобри. За да използвате своето, поискайте от Coach нова връзка. Нищо не е одобрено.",
	"bn": "এতে একটি taf আপনার অ্যাকাউন্টের অন্য কারও সাইন-ইন ব্যবহার করে কিছু বদলাতে পারবে, তাই শুধু তিনিই এটি অনুমোদন করতে পারেন। নিজেরটি ব্যবহার করতে Coach-কে নতুন সংযোগ করতে বলুন। কিছুই অনুমোদন করা হয়নি।",
	"ca": "Això permetria a un taf canviar coses amb l'inici de sessió d'una altra persona del teu compte, així que només ella ho pot aprovar. Per fer servir el teu, demana a Coach una connexió nova. No s'ha aprovat res.",
	"cs": "Tím by taf mohl něco měnit přes přihlášení někoho jiného z vašeho účtu, takže to může schválit jen on. Chcete-li použít své, požádejte Coache o nové připojení. Nic nebylo schváleno.",
	"dv": "މިއީ ތިޔަ އެކައުންޓުގެ އެހެން މީހެއްގެ ސައިން-އިން މެދުވެރިކޮށް taf އަކަށް ކަންތައްތައް ބަދަލުކުރެވޭނެ ގޮތެކެވެ، އެހެންކަމުން މިކަން އެޕްރޫވް ކުރެވޭނީ އެކަނި އެ މީހަކަށެވެ. އަމިއްލަ ސައިން-އިން ބޭނުންކުރުމަށް Coach ކައިރިން އައު ގުޅުމަކަށް އެދޭށެވެ. އެއްވެސް ކަމަކަށް ހުއްދަ ދީފައެއް ނުވެއެވެ.",
	"dz": "འདི་གིས་ taf ཅིག་ལུ་ ཁྱོད་ཀྱི་རྩིས་ཐོ་ནང་གི་ མི་གཞན་གྱི་ ནང་བསྐྱོད་ཐོག་ལས་ བསྒྱུར་བཅོས་འབད་བཅུགཔ་ཨིནམ་ལས་ ཁོ་རང་རྐྱངམ་གཅིག་གིས་ གནང་བ་བྱིན་ཚུགས། རང་གི་ ལག་ལེན་འཐབ་ནི་ལུ་ Coach ལུ་ མཐུད་ལམ་གསརཔ་ཅིག་ ཞུ། གནང་བ་ག་ནི་ཡང་ མ་བྱིན།",
	"el": "Αυτό θα επέτρεπε σε ένα taf να αλλάξει πράγματα με τη σύνδεση κάποιου άλλου στον λογαριασμό σας, οπότε μόνο εκείνος μπορεί να το εγκρίνει. Για να χρησιμοποιήσετε τη δική σας, ζητήστε από τον Coach μια νέα σύνδεση. Δεν εγκρίθηκε τίποτα.",
	"et": "See lubaks tafil muuta asju kellegi teise sisselogimisega sinu kontol, seega saab selle kinnitada ainult tema. Enda oma kasutamiseks palu Coachilt uut ühendust. Midagi ei kinnitatud.",
	"he": "זה יאפשר ל-taf לשנות דברים דרך ההתחברות של מישהו אחר בחשבון שלך, ולכן רק אותו אדם יכול לאשר. כדי להשתמש בהתחברות שלך, יש לבקש מ-Coach חיבור חדש. שום דבר לא אושר.",
	"hr": "Ovo bi tafu omogućilo da nešto mijenja putem prijave druge osobe na vašem računu, pa to može odobriti samo ona. Za vlastitu prijavu zatražite od Coacha novu vezu. Ništa nije odobreno.",
	"hu": "Ezzel egy taf valaki más bejelentkezésével módosíthatna dolgokat a fiókodban, ezért csak ő hagyhatja jóvá. A sajátodhoz kérj új kapcsolatot Coachtól. Semmi sem lett jóváhagyva.",
	"hy": "Սա թույլ կտա taf-ին բաներ փոխել ձեր հաշվի մեկ այլ անձի մուտքով, ուստի միայն նա կարող է հաստատել։ Ձերն օգտագործելու համար Coach-ից նոր կապ խնդրեք։ Ոչինչ չի հաստատվել։",
	"id": "Ini memungkinkan taf mengubah sesuatu lewat login orang lain di akun Anda, jadi hanya orang itu yang dapat menyetujuinya. Untuk memakai login Anda sendiri, minta sambungan baru ke Coach. Tidak ada yang disetujui.",
	"ja": "これを承認すると、tafがアカウント内の別の人のサインインを使って変更を行えるようになるため、承認できるのはその人だけです。ご自身のサインインを使うには、Coachに新しい接続を頼んでください。何も承認されていません。",
	"ka": "ეს taf-ს თქვენი ანგარიშის სხვა ადამიანის შესვლით რაღაცების შეცვლის საშუალებას მისცემს, ამიტომ დამტკიცება მხოლოდ მას შეუძლია. საკუთარის გამოსაყენებლად Coach-ს ახალი კავშირი სთხოვეთ. არაფერი დამტკიცებულა.",
	"km": "នេះអនុញ្ញាតឱ្យ taf ផ្លាស់ប្ដូរអ្វីៗតាមរយៈការចូលរបស់អ្នកផ្សេងក្នុងគណនីរបស់អ្នក ដូច្នេះមានតែគាត់ទេដែលអាចយល់ព្រមបាន។ ដើម្បីប្រើការចូលរបស់អ្នកផ្ទាល់ សូមសុំ Coach ឱ្យបង្កើតការតភ្ជាប់ថ្មី។ គ្មានអ្វីត្រូវបានយល់ព្រមទេ។",
	"ko": "이렇게 하면 taf가 계정에 있는 다른 사람의 로그인으로 무언가를 변경할 수 있으므로 그 사람만 승인할 수 있습니다. 본인의 로그인을 쓰려면 Coach에게 새 연결을 요청하세요. 아무것도 승인되지 않았습니다.",
	"lo": "ອັນນີ້ຈະໃຫ້ taf ປ່ຽນແປງສິ່ງຕ່າງໆຜ່ານການເຂົ້າສູ່ລະບົບຂອງຄົນອື່ນໃນບັນຊີຂອງທ່ານ, ສະນັ້ນມີແຕ່ຜູ້ນັ້ນທີ່ອະນຸມັດໄດ້. ເພື່ອໃຊ້ຂອງທ່ານເອງ, ໃຫ້ຂໍການເຊື່ອມຕໍ່ໃໝ່ຈາກ Coach. ບໍ່ມີຫຍັງຖືກອະນຸມັດ.",
	"lt": "Tai leistų tafui ką nors keisti naudojant kito jūsų paskyros žmogaus prisijungimą, todėl patvirtinti gali tik jis. Norėdami naudoti savo, paprašykite Coach naujo ryšio. Nieko nepatvirtinta.",
	"lv": "Tas ļautu tafam kaut ko mainīt, izmantojot cita jūsu konta cilvēka pieteikšanos, tāpēc apstiprināt var tikai viņš. Lai izmantotu savu, palūdziet Coach jaunu savienojumu. Nekas netika apstiprināts.",
	"mk": "Ова би му овозможило на taf да менува нешта преку најавата на друго лице на вашата сметка, па само тоа може да го одобри. За да ја користите својата, побарајте нова врска од Coach. Ништо не е одобрено.",
	"mn": "Энэ нь taf-д таны бүртгэл дэх өөр хүний нэвтрэлтээр ямар нэг зүйл өөрчлөх боломж олгох тул зөвхөн тэр хүн зөвшөөрч чадна. Өөрийнхөө нэвтрэлтийг ашиглахын тулд Coach-оос шинэ холболт хүсээрэй. Юу ч зөвшөөрөгдөөгүй.",
	"ne": "यसले taf लाई तपाईंको खाताका अर्को व्यक्तिको साइन-इनबाट कुराहरू बदल्न दिन्छ, त्यसैले उहाँले मात्र यो स्वीकृत गर्न सक्नुहुन्छ। आफ्नै प्रयोग गर्न Coach सँग नयाँ जडान माग्नुहोस्। केही पनि स्वीकृत भएन।",
	"ro": "Aceasta i-ar permite unui taf să schimbe lucruri prin autentificarea altei persoane din contul dvs., așa că doar acea persoană poate aproba. Pentru a o folosi pe a dvs., cereți-i lui Coach o conexiune nouă. Nu s-a aprobat nimic.",
	"si": "මෙයින් ඔබේ ගිණුමේ වෙනත් කෙනෙකුගේ පිවිසුම හරහා දේවල් වෙනස් කිරීමට taf එකකට ඉඩ ලැබේ, එබැවින් මෙය අනුමත කළ හැක්කේ එම පුද්ගලයාට පමණි. ඔබේම පිවිසුම භාවිත කිරීමට Coach ගෙන් නව සම්බන්ධතාවක් ඉල්ලන්න. කිසිවක් අනුමත කළේ නැත.",
	"sk": "Tým by taf mohol niečo meniť cez prihlásenie niekoho iného z vášho účtu, takže to môže schváliť iba on. Ak chcete použiť svoje, požiadajte Coacha o nové pripojenie. Nič nebolo schválené.",
	"sl": "To bi tafu omogočilo spreminjanje stvari prek prijave druge osebe v vašem računu, zato lahko to odobri samo ona. Za uporabo svoje prosite Coacha za novo povezavo. Nič ni bilo odobreno.",
	"sq": "Kjo do t'i lejonte një taf-i të ndryshojë gjëra me hyrjen e dikujt tjetër në llogarinë tuaj, ndaj vetëm ai person mund ta miratojë. Për të përdorur tuajën, kërkojini Coach-it një lidhje të re. Nuk u miratua asgjë.",
	"sr": "Ovo bi tafu omogućilo da nešto menja preko prijave druge osobe na vašem nalogu, pa to može da odobri samo ona. Za svoju prijavu zatražite od Coacha novu vezu. Ništa nije odobreno.",
	"ta": "இது உங்கள் கணக்கில் உள்ள வேறொருவரின் உள்நுழைவு மூலம் ஒரு taf மாற்றங்கள் செய்ய அனுமதிக்கும், எனவே அவர் மட்டுமே இதை அங்கீகரிக்க முடியும். உங்களுடையதைப் பயன்படுத்த, Coach-இடம் புதிய இணைப்பைக் கேளுங்கள். எதுவும் அங்கீகரிக்கப்படவில்லை.",
	"tg": "Ин ба taf имкон медиҳад, ки тавассути вуруди шахси дигари ҳисоби шумо чизеро тағйир диҳад, бинобар ин танҳо ӯ метавонад онро тасдиқ кунад. Барои истифодаи вуруди худ аз Coach пайвасти нав пурсед. Ҳеҷ чиз тасдиқ нашуд.",
	"th": "การอนุมัตินี้จะให้ taf เปลี่ยนแปลงสิ่งต่างๆ ผ่านการลงชื่อเข้าใช้ของคนอื่นในบัญชีของคุณ จึงมีเพียงคนนั้นที่อนุมัติได้ หากต้องการใช้ของคุณเอง โปรดขอการเชื่อมต่อใหม่จาก Coach ยังไม่มีการอนุมัติใดๆ",
	"tr": "Bu, bir taf'ın hesabınızdaki başka birinin oturumuyla değişiklik yapmasına izin verir; bu yüzden yalnızca o kişi onaylayabilir. Kendi oturumunuzu kullanmak için Coach'tan yeni bir bağlantı isteyin. Hiçbir şey onaylanmadı.",
	"vi": "Việc này cho phép taf thực hiện thay đổi qua lượt đăng nhập của người khác trong tài khoản của bạn, nên chỉ người đó mới có thể phê duyệt. Để dùng lượt đăng nhập của bạn, hãy nhờ Coach tạo kết nối mới. Chưa có gì được phê duyệt.",
	"zh": "這會讓 taf 透過您帳戶中其他人的登入進行變更，因此只有該使用者可以核准。若要使用您自己的登入，請向 Coach 要求建立新的連線。未核准任何項目。",
}
