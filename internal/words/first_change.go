package words

// FirstChangeIn is the line, in lang, under a connection that would be the first to do more than look through a sign-in or key
// that's there. It's part of what the person signs. English for a language planque doesn't speak.
func FirstChangeIn(lang string) string {
	if s, ok := firstChange[lang]; ok {
		return s
	}
	return firstChange["en"]
}

var firstChange = map[string]string{
	"en": "Until now, this connection was only for looking. With this yes, this taf can also change things with it.",
	"de": "Bisher war diese Verbindung nur zum Ansehen da. Mit diesem Ja kann dieser taf damit auch etwas ändern.",
	"fr": "Jusqu'ici, cette connexion servait seulement à consulter. Avec ce oui, ce taf peut aussi modifier des choses avec elle.",
	"es": "Hasta ahora, esta conexión era solo para consultar. Con este sí, este taf también puede cambiar cosas con ella.",
	"it": "Finora questa connessione serviva solo a consultare. Con questo sì, questo taf può anche modificare cose con essa.",
	"pt": "Até agora, esta ligação servia apenas para consultar. Com este sim, este taf também pode alterar coisas com ela.",
	"nl": "Tot nu toe was deze verbinding alleen om te kijken. Met deze ja kan deze taf er ook dingen mee wijzigen.",
	"pl": "Do tej pory to połączenie służyło tylko do przeglądania. Po tej zgodzie ten taf może też coś przez nie zmieniać.",
	"ar": "حتى الآن كان هذا الاتصال للاطلاع فقط. بهذه الموافقة يمكن لهذا الـ taf أيضًا إجراء تغييرات من خلاله.",
	"az": "İndiyədək bu bağlantı yalnız baxmaq üçün idi. Bu razılıqla bu taf onunla dəyişiklik də edə bilər.",
	"bg": "Досега тази връзка беше само за преглед. С това „да“ този taf може и да променя неща чрез нея.",
	"bn": "এখন পর্যন্ত এই সংযোগ ছিল শুধু দেখার জন্য। এই সম্মতিতে এই taf এটি দিয়ে পরিবর্তনও করতে পারবে।",
	"ca": "Fins ara, aquesta connexió era només per consultar. Amb aquest sí, aquest taf també pot canviar coses amb ella.",
	"cs": "Dosud bylo toto připojení jen k prohlížení. S tímto souhlasem přes něj může tento taf také něco měnit.",
	"dv": "މިހާތަނަށް މި ގުޅުމަކީ ހަމައެކަނި ބެލުމަށް ބޭނުންކުރި އެއްޗެކެވެ. މި އާއެކަކާއެކު މި taf އަށް މީގެ ތެރެއިން ކަންތައްތައް ބަދަލުވެސް ކުރެވޭނެއެވެ.",
	"dz": "ད་ལྟོ་ཚུན་ མཐུད་ལམ་འདི་ བལྟ་ནི་རྐྱངམ་གཅིག་གི་དོན་ལུ་ཨིན། གནང་བ་འདི་དང་གཅིག་ཁར་ taf འདི་གིས་ དེའི་ཐོག་ལས་ བསྒྱུར་བཅོས་ཡང་ འབད་ཚུགས།",
	"el": "Μέχρι τώρα αυτή η σύνδεση ήταν μόνο για προβολή. Με αυτό το ναι, αυτό το taf μπορεί και να αλλάζει πράγματα μέσω αυτής.",
	"et": "Seni oli see ühendus ainult vaatamiseks. Selle jah-sõnaga saab see taf selle kaudu ka asju muuta.",
	"he": "עד עכשיו החיבור הזה היה לצפייה בלבד. עם האישור הזה, ה-taf הזה יכול גם לשנות דברים דרכו.",
	"hr": "Dosad je ova veza bila samo za pregledavanje. Ovim pristankom ovaj taf preko nje može i nešto mijenjati.",
	"hu": "Eddig ez a kapcsolat csak megtekintésre szolgált. Ezzel az igennel ez a taf módosítani is tud vele.",
	"hy": "Մինչև հիմա այս կապը միայն դիտելու համար էր։ Այս համաձայնությամբ այս taf-ը կարող է դրանով նաև փոփոխություններ անել։",
	"id": "Sampai sekarang, sambungan ini hanya untuk melihat. Dengan persetujuan ini, taf ini juga bisa mengubah sesuatu dengannya.",
	"ja": "これまで、この接続は見るためだけのものでした。ここで承認すると、このtafはこの接続で変更もできるようになります。",
	"ka": "აქამდე ეს კავშირი მხოლოდ სანახავად იყო. ამ თანხმობით ამ taf-ს მისი მეშვეობით ცვლილებების შეტანაც შეეძლება.",
	"km": "មកទល់ពេលនេះ ការតភ្ជាប់នេះសម្រាប់តែមើលប៉ុណ្ណោះ។ ដោយការយល់ព្រមនេះ taf នេះក៏អាចផ្លាស់ប្តូរអ្វីៗតាមរយៈវាបានដែរ។",
	"ko": "지금까지 이 연결은 보기 전용이었습니다. 이번에 승인하면 이 taf가 이 연결로 변경도 할 수 있습니다.",
	"lo": "ມາຮອດຕອນນີ້ ການເຊື່ອມຕໍ່ນີ້ມີໄວ້ເບິ່ງເທົ່ານັ້ນ. ດ້ວຍການອະນຸມັດນີ້ taf ນີ້ຍັງສາມາດປ່ຽນແປງສິ່ງຕ່າງໆຜ່ານມັນໄດ້.",
	"lt": "Iki šiol šis ryšys buvo skirtas tik peržiūrai. Šiuo sutikimu šis taf per jį galės ir ką nors keisti.",
	"lv": "Līdz šim šis savienojums bija tikai apskatei. Ar šo piekrišanu šis taf ar to var arī kaut ko mainīt.",
	"mk": "Досега оваа врска беше само за прегледување. Со ова „да“, овој taf може и да менува работи преку неа.",
	"mn": "Өнөөг хүртэл энэ холболт зөвхөн харахад зориулагдсан байсан. Энэ зөвшөөрлөөр энэ taf түүгээр өөрчлөлт ч хийх боломжтой болно.",
	"ne": "अहिलेसम्म यो जडान हेर्नका लागि मात्र थियो। यो सहमतिले यो taf ले यसमार्फत परिवर्तन पनि गर्न सक्छ।",
	"ro": "Până acum, această conexiune era doar pentru vizualizare. Cu acest da, acest taf poate și să schimbe lucruri prin ea.",
	"si": "මේ දක්වා මෙම සම්බන්ධතාව බැලීම සඳහා පමණක් විය. මෙම අනුමැතියෙන් මෙම taf එකට එය හරහා වෙනස්කම් ද කළ හැකිය.",
	"sk": "Doteraz bolo toto pripojenie len na prezeranie. S týmto súhlasom môže tento taf cez neho aj niečo meniť.",
	"sl": "Doslej je bila ta povezava samo za ogled. S to odobritvijo lahko ta taf prek nje tudi kaj spremeni.",
	"sq": "Deri tani, kjo lidhje ishte vetëm për të parë. Me këtë po, ky taf mund edhe të ndryshojë gjëra me të.",
	"sr": "Do sada je ova veza bila samo za pregled. Ovim pristankom ovaj taf preko nje može i nešto da menja.",
	"ta": "இதுவரை இந்த இணைப்பு பார்ப்பதற்கு மட்டுமே இருந்தது. இந்த ஒப்புதலுடன் இந்த taf இதன் மூலம் மாற்றங்களும் செய்யலாம்.",
	"tg": "То ҳол ин пайваст танҳо барои дидан буд. Бо ин розигӣ ин taf метавонад тавассути он чизҳоро тағйир ҳам диҳад.",
	"th": "จนถึงตอนนี้ การเชื่อมต่อนี้มีไว้ดูเท่านั้น เมื่ออนุมัติครั้งนี้ taf นี้จะเปลี่ยนแปลงสิ่งต่างๆ ผ่านการเชื่อมต่อนี้ได้ด้วย",
	"tr": "Şimdiye kadar bu bağlantı yalnızca bakmak içindi. Bu onayla bu taf onunla değişiklik de yapabilir.",
	"vi": "Cho đến nay, kết nối này chỉ dùng để xem. Với lần đồng ý này, taf này cũng có thể thay đổi mọi thứ qua kết nối đó.",
	"zh": "到目前為止，這個連線只用來查看。您同意後，這個 taf 也能透過它進行變更。",
}
