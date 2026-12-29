package words

// SignInByAnotherIn is what a person reads, in lang, when their yes on a connection whose unfinished sign-in somebody else on
// the account started is refused (sign_in_by_another): only that person finishes it, and how to use their own instead.
func SignInByAnotherIn(lang string) string {
	if s, ok := signInByAnother[lang]; ok {
		return s
	}
	return signInByAnother["en"]
}

var signInByAnother = map[string]string{
	"en": "Someone else on this account started signing in to this app, so only they can finish it. To use your own sign-in, remove this connection and connect again. Nothing was approved.",
	"de": "Eine andere Person in deinem Konto hat die Anmeldung bei dieser App begonnen, also kann nur sie sie abschließen. Für deine eigene Anmeldung entferne diese Verbindung und verbinde neu. Es wurde nichts genehmigt.",
	"fr": "Une autre personne de votre compte a commencé à se connecter à cette app, elle seule peut donc finir. Pour utiliser votre propre connexion, supprimez cette connexion et connectez-vous à nouveau. Rien n'a été approuvé.",
	"es": "Otra persona de tu cuenta empezó a iniciar sesión en esta app, así que solo ella puede terminarlo. Para usar tu propio inicio de sesión, quita esta conexión y vuelve a conectar. No se aprobó nada.",
	"it": "Un'altra persona del tuo account ha iniziato l'accesso a questa app, quindi solo lei può completarlo. Per usare il tuo accesso, rimuovi questa connessione e connettiti di nuovo. Non è stato approvato nulla.",
	"pt": "Outra pessoa da sua conta começou a iniciar sessão nesta app, por isso só ela a pode concluir. Para usar o seu próprio início de sessão, remova esta ligação e ligue-se de novo. Nada foi aprovado.",
	"nl": "Iemand anders in je account is begonnen met inloggen bij deze app, dus alleen diegene kan het afmaken. Wil je je eigen aanmelding gebruiken, verwijder dan deze verbinding en maak opnieuw verbinding. Er is niets goedgekeurd.",
	"pl": "Ktoś inny z Twojego konta zaczął logowanie do tej aplikacji, więc tylko ta osoba może je dokończyć. Aby użyć własnego logowania, usuń to połączenie i połącz się ponownie. Niczego nie zatwierdzono.",
	"ar": "بدأ شخص آخر في حسابك تسجيل الدخول إلى هذا التطبيق، لذا لا يمكن لغيره إكماله. لاستخدام تسجيل دخولك، أزِل هذا الاتصال واتصل من جديد. لم تتم الموافقة على أي شيء.",
	"az": "Hesabınızdakı başqa biri bu tətbiqə girişə başlayıb, ona görə onu yalnız həmin şəxs bitirə bilər. Öz girişinizi istifadə etmək üçün bu bağlantını silin və yenidən qoşulun. Heç nə təsdiqlənmədi.",
	"bg": "Друг човек от акаунта ви е започнал вход в това приложение, затова само той може да го завърши. За да използвате своя вход, премахнете тази връзка и се свържете отново. Нищо не е одобрено.",
	"bn": "আপনার অ্যাকাউন্টের অন্য কেউ এই অ্যাপে সাইন-ইন শুরু করেছেন, তাই শুধু তিনিই এটি শেষ করতে পারবেন। নিজের সাইন-ইন ব্যবহার করতে এই সংযোগটি সরিয়ে আবার সংযোগ করুন। কিছুই অনুমোদন করা হয়নি।",
	"ca": "Una altra persona del teu compte ha començat a iniciar la sessió en aquesta app, així que només ella la pot acabar. Per fer servir el teu inici de sessió, treu aquesta connexió i torna a connectar. No s'ha aprovat res.",
	"cs": "Někdo jiný z vašeho účtu začal přihlášení do této aplikace, takže ho může dokončit jen on. Chcete-li použít vlastní přihlášení, odeberte toto připojení a připojte se znovu. Nic nebylo schváleno.",
	"dv": "ތިޔަ އެކައުންޓުގެ އެހެން މީހަކު މި އެޕަށް ސައިން-އިން ވުން ފައްޓާފައިވާތީ، އެކަން ނިންމޭނީ އެކަނި އެމީހަކަށެވެ. ތިޔަބައިމީހާގެ އަމިއްލަ ސައިން-އިން ބޭނުންކުރުމަށް، މި ކަނެކްޝަން ނައްތާލުމަށްފަހު އަލުން ކަނެކްޓް ކުރައްވާ. އެއްވެސް ކަމަކަށް ހުއްދަ ދީފައެއް ނުވެއެވެ.",
	"dz": "ཁྱོད་ཀྱི་རྩིས་ཐོ་ནང་གི་ མི་གཞན་ཅིག་གིས་ ཨེབ་འདི་ནང་ ནང་བསྐྱོད་འགོ་བཙུགས་ཡོདཔ་ལས་ མཇུག་བསྡུ་ཚུགས་མི་ ཁོ་རྐྱངམ་ཅིག་ཨིན། ཁྱོད་རའི་ནང་བསྐྱོད་ལག་ལེན་འཐབ་ནིའི་དོན་ལུ་ མཐུད་ལམ་འདི་ བཏོན་ཞིནམ་ལས་ ལོག་མཐུད། གནང་བ་ག་ནི་ཡང་ མ་བྱིན།",
	"el": "Κάποιος άλλος στον λογαριασμό σας ξεκίνησε τη σύνδεση σε αυτή την εφαρμογή, οπότε μόνο εκείνος μπορεί να την ολοκληρώσει. Για να χρησιμοποιήσετε τη δική σας σύνδεση, αφαιρέστε αυτή τη σύνδεση και συνδεθείτε ξανά. Δεν εγκρίθηκε τίποτα.",
	"et": "Keegi teine sinu kontol alustas selle rakendusse sisselogimist, seega saab selle lõpetada ainult tema. Oma sisselogimise kasutamiseks eemalda see ühendus ja ühenda uuesti. Midagi ei kinnitatud.",
	"he": "מישהו אחר בחשבון שלך התחיל להתחבר לאפליקציה הזו, ולכן רק הוא יכול לסיים. כדי להשתמש בהתחברות שלך, יש להסיר את החיבור הזה ולהתחבר מחדש. שום דבר לא אושר.",
	"hr": "Netko drugi na vašem računu započeo je prijavu u ovu aplikaciju, pa je samo on može dovršiti. Za vlastitu prijavu uklonite ovu vezu i povežite se ponovno. Ništa nije odobreno.",
	"hu": "Valaki más a fiókodban elkezdett bejelentkezni ebbe az alkalmazásba, ezért csak ő fejezheti be. A saját bejelentkezésedhez távolítsd el ezt a kapcsolatot, és csatlakozz újra. Semmi sem lett jóváhagyva.",
	"hy": "Ձեր հաշվի մեկ այլ անձ սկսել է մուտքն այս հավելված, ուստի միայն նա կարող է ավարտել այն։ Ձեր մուտքն օգտագործելու համար հեռացրեք այս կապը և նորից միացեք։ Ոչինչ չի հաստատվել։",
	"id": "Orang lain di akun Anda mulai login ke aplikasi ini, jadi hanya orang itu yang dapat menyelesaikannya. Untuk memakai login Anda sendiri, hapus sambungan ini lalu sambungkan lagi. Tidak ada yang disetujui.",
	"ja": "このアカウントの別の人がこのアプリへのサインインを始めたため、完了できるのはその人だけです。ご自身のサインインを使うには、この接続を削除して接続し直してください。何も承認されていません。",
	"ka": "თქვენი ანგარიშის სხვა ადამიანმა ამ აპში შესვლა დაიწყო, ამიტომ დასრულება მხოლოდ მას შეუძლია. საკუთარი შესვლის გამოსაყენებლად წაშალეთ ეს კავშირი და თავიდან დაუკავშირდით. არაფერი დამტკიცებულა.",
	"km": "មានអ្នកផ្សេងក្នុងគណនីរបស់អ្នកបានចាប់ផ្ដើមចូលកម្មវិធីនេះ ដូច្នេះមានតែគាត់ទេដែលអាចបញ្ចប់វាបាន។ ដើម្បីប្រើការចូលរបស់អ្នកផ្ទាល់ សូមដកការភ្ជាប់នេះចេញ ហើយភ្ជាប់ម្ដងទៀត។ គ្មានអ្វីត្រូវបានយល់ព្រមទេ។",
	"ko": "이 계정의 다른 사람이 이 앱에 로그인하기 시작했으므로 그 사람만 마칠 수 있습니다. 본인의 로그인을 쓰려면 이 연결을 삭제하고 다시 연결하세요. 아무것도 승인되지 않았습니다.",
	"lo": "ມີຄົນອື່ນໃນບັນຊີຂອງທ່ານເລີ່ມເຂົ້າສູ່ລະບົບແອັບນີ້ແລ້ວ ສະນັ້ນມີແຕ່ຜູ້ນັ້ນທີ່ເຮັດໃຫ້ສຳເລັດໄດ້. ເພື່ອໃຊ້ການເຂົ້າສູ່ລະບົບຂອງທ່ານເອງ ໃຫ້ລຶບການເຊື່ອມຕໍ່ນີ້ອອກ ແລ້ວເຊື່ອມຕໍ່ໃໝ່. ບໍ່ມີຫຍັງຖືກອະນຸມັດ.",
	"lt": "Kitas jūsų paskyros žmogus pradėjo jungtis prie šios programos, todėl užbaigti gali tik jis. Norėdami naudoti savo prisijungimą, pašalinkite šį ryšį ir prisijunkite iš naujo. Nieko nepatvirtinta.",
	"lv": "Kāds cits jūsu kontā sāka pieteikties šajā lietotnē, tāpēc pabeigt to var tikai viņš. Lai izmantotu savu pieteikšanos, noņemiet šo savienojumu un savienojieties vēlreiz. Nekas netika apstiprināts.",
	"mk": "Друго лице на вашата сметка започна најава во оваа апликација, па само тоа може да ја заврши. За да ја користите својата најава, отстранете ја оваа врска и поврзете се повторно. Ништо не е одобрено.",
	"mn": "Таны бүртгэл дэх өөр хүн энэ аппад нэвтэрч эхэлсэн тул зөвхөн тэр хүн дуусгаж чадна. Өөрийнхөө нэвтрэлтийг ашиглахын тулд энэ холболтыг устгаад дахин холбогдоно уу. Юу ч зөвшөөрөгдөөгүй.",
	"ne": "तपाईंको खाताका अर्को व्यक्तिले यो एपमा साइन-इन सुरु गर्नुभएको छ, त्यसैले उहाँले मात्र यसलाई पूरा गर्न सक्नुहुन्छ। आफ्नै साइन-इन प्रयोग गर्न यो जडान हटाएर फेरि जडान गर्नुहोस्। केही पनि स्वीकृत भएन।",
	"ro": "O altă persoană din contul dvs. a început autentificarea în această aplicație, așa că doar acea persoană o poate termina. Pentru a folosi autentificarea dvs., eliminați această conexiune și conectați-vă din nou. Nu s-a aprobat nimic.",
	"si": "ඔබේ ගිණුමේ වෙනත් අයෙකු මෙම යෙදුමට පිවිසීම ආරම්භ කළ බැවින් එය අවසන් කළ හැක්කේ ඔවුන්ට පමණි. ඔබේම පිවිසුම භාවිත කිරීමට මෙම සම්බන්ධතාව ඉවත් කර නැවත සම්බන්ධ වන්න. කිසිවක් අනුමත කළේ නැත.",
	"sk": "Niekto iný z vášho účtu začal prihlásenie do tejto aplikácie, takže ho môže dokončiť iba on. Ak chcete použiť vlastné prihlásenie, odstráňte toto pripojenie a pripojte sa znova. Nič nebolo schválené.",
	"sl": "Nekdo drug v vašem računu je začel prijavo v to aplikacijo, zato jo lahko konča samo on. Za uporabo svoje prijave odstranite to povezavo in se znova povežite. Nič ni bilo odobreno.",
	"sq": "Dikush tjetër në llogarinë tuaj nisi hyrjen në këtë aplikacion, ndaj vetëm ai mund ta përfundojë. Për të përdorur hyrjen tuaj, hiqeni këtë lidhje dhe lidhuni sërish. Nuk u miratua asgjë.",
	"sr": "Neko drugi na vašem nalogu započeo je prijavu u ovu aplikaciju, pa samo on može da je dovrši. Za svoju prijavu uklonite ovu vezu i povežite se ponovo. Ništa nije odobreno.",
	"ta": "உங்கள் கணக்கில் உள்ள வேறொருவர் இந்தப் பயன்பாட்டில் உள்நுழையத் தொடங்கியுள்ளார், எனவே அவர் மட்டுமே அதை முடிக்க முடியும். உங்கள் சொந்த உள்நுழைவைப் பயன்படுத்த, இந்த இணைப்பை அகற்றி மீண்டும் இணைக்கவும். எதுவும் அங்கீகரிக்கப்படவில்லை.",
	"tg": "Шахси дигари ҳисоби шумо воридшавӣ ба ин барномаро оғоз кард, бинобар ин танҳо ӯ метавонад онро анҷом диҳад. Барои истифодаи воридшавии худ ин пайвастро хориҷ кунед ва аз нав пайваст шавед. Ҳеҷ чиз тасдиқ нашуд.",
	"th": "มีคนอื่นในบัญชีของคุณเริ่มลงชื่อเข้าใช้แอปนี้แล้ว จึงมีเพียงคนนั้นที่ทำให้เสร็จได้ หากต้องการใช้การลงชื่อเข้าใช้ของคุณเอง ให้นำการเชื่อมต่อนี้ออกแล้วเชื่อมต่อใหม่ ยังไม่มีการอนุมัติใดๆ",
	"tr": "Hesabınızdaki başka biri bu uygulamada oturum açmaya başladı, bu yüzden yalnızca o kişi bitirebilir. Kendi oturumunuzu kullanmak için bu bağlantıyı kaldırın ve yeniden bağlanın. Hiçbir şey onaylanmadı.",
	"vi": "Một người khác trong tài khoản của bạn đã bắt đầu đăng nhập vào ứng dụng này, nên chỉ người đó mới có thể hoàn tất. Để dùng lượt đăng nhập của bạn, hãy xóa kết nối này rồi kết nối lại. Chưa có gì được phê duyệt.",
	"zh": "您帳戶中的其他人已開始登入這個應用程式，因此只有該使用者可以完成。若要使用您自己的登入，請移除這個連線後重新連線。未核准任何項目。",
}
