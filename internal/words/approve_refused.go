package words

// Refused is one language's words for an approval planque refuses: what the
// person reads under the approval that didn't go through, and what to do
// next. Each says nothing was approved, as nothing was. planque's own
// English (`error`) stays beside it, for Coach and the logs, with a code;
// no app reads either to choose these words. A field ending in F is a
// format: the vendor's name, as the person knows it.
type Refused struct {
	NotThis       string // the signed approval isn't this connection's request as it stands
	UpdateApp     string // a fresh yes from an app too old to show which connections come back with it
	ListUnread    string // which connections a fresh yes brings back couldn't be read: nothing approved, try again
	WordsUnsigned string // tools added, signed without the words shown (an older app)
	NoTools       string // nothing chosen yet to approve
	WithKey       string // an API key's connection, approved with its key
	ProviderF     string // the vendor: its sign-in is the connection provider's
	SharedSignIn  string // it uses another connection's sign-in
	Connected     string // already connected: nothing to approve again
	Removed       string // removed (disconnected)
	Failed        string // its setup failed
	Late          string // the time to approve it passed
	NotNow        string // any other state
}

// ApproveRefused is lang's words for an approval planque refuses,
// English's for a language planque doesn't speak.
func ApproveRefused(lang string) Refused {
	if r, ok := refused[lang]; ok {
		return r
	}
	return refused["en"]
}

// refused is every language's words for a refused approval. Each language
// has every field (approve_refused_test.go). First drafts, fixed forward by
// native readers (the owner's rule).
var refused = map[string]Refused{
	"en": {
		NotThis:       "This approval doesn't match what this connection asks for now, so nothing was approved. Open it again to read what it asks.",
		UpdateApp:     "This version of tafs can't show which connections come back with this one, so nothing was approved. Update tafs, then say yes again.",
		ListUnread:    "tafs couldn't read which connections come back with this one, so nothing was approved. Try again in a moment.",
		WordsUnsigned: "Nothing was added: this approval didn't carry the words shown with these tools. Update tafs, then approve them again.",
		NoTools:       "There's nothing to approve on this connection yet: no tools have been chosen for it.",
		WithKey:       "This connection is approved with its API key, on the key's own screen. Nothing was approved here.",
		ProviderF:     "To sign in to %s again, remove this connection and connect it again. Nothing changed.",
		SharedSignIn:  "This connection uses another connection's sign-in. Sign in again on that one: every connection that uses it gets the new sign-in. Nothing changed.",
		Connected:     "This connection is already connected. Nothing changed.",
		Removed:       "This connection was removed, so it can't be approved. Connect the app again.",
		Failed:        "This connection's setup didn't finish, so it can't be approved. Connect the app again.",
		Late:          "The time to approve this connection has passed, and its sign-in is being removed. Connect the app again.",
		NotNow:        "This connection can't be approved as it stands now. Nothing was approved.",
	},
	"de": {
		NotThis:       "Diese Genehmigung passt nicht zu dem, was diese Verbindung jetzt anfragt, daher wurde nichts genehmigt. Öffne sie erneut, um zu lesen, was sie anfragt.",
		UpdateApp:     "Diese Version von tafs kann nicht zeigen, welche Verbindungen mit dieser zurückkommen, daher wurde nichts genehmigt. Aktualisiere tafs und stimme dann erneut zu.",
		ListUnread:    "tafs konnte nicht lesen, welche Verbindungen mit dieser zurückkommen, daher wurde nichts genehmigt. Versuche es gleich noch einmal.",
		WordsUnsigned: "Nichts wurde hinzugefügt: Diese Genehmigung enthielt nicht die Worte, die mit diesen Tools angezeigt wurden. Aktualisiere tafs und genehmige sie dann erneut.",
		NoTools:       "Bei dieser Verbindung gibt es noch nichts zu genehmigen: Es wurden noch keine Tools für sie ausgewählt.",
		WithKey:       "Diese Verbindung wird mit ihrem API-Schlüssel genehmigt, auf dem eigenen Bildschirm des Schlüssels. Hier wurde nichts genehmigt.",
		ProviderF:     "Um dich erneut bei %s anzumelden, entferne diese Verbindung und verbinde sie neu. Nichts hat sich geändert.",
		SharedSignIn:  "Diese Verbindung nutzt die Anmeldung einer anderen Verbindung. Melde dich dort erneut an: Jede Verbindung, die sie nutzt, erhält die neue Anmeldung. Nichts hat sich geändert.",
		Connected:     "Diese Verbindung ist bereits verbunden. Nichts hat sich geändert.",
		Removed:       "Diese Verbindung wurde entfernt und kann daher nicht genehmigt werden. Verbinde die App erneut.",
		Failed:        "Die Einrichtung dieser Verbindung wurde nicht abgeschlossen, daher kann sie nicht genehmigt werden. Verbinde die App erneut.",
		Late:          "Die Zeit, diese Verbindung zu genehmigen, ist abgelaufen, und ihre Anmeldung wird entfernt. Verbinde die App erneut.",
		NotNow:        "Diese Verbindung kann in ihrem jetzigen Zustand nicht genehmigt werden. Es wurde nichts genehmigt.",
	},
	"fr": {
		NotThis:       "Cette approbation ne correspond pas à ce que cette connexion demande maintenant : rien n'a été approuvé. Rouvrez-la pour lire ce qu'elle demande.",
		UpdateApp:     "Cette version de tafs ne peut pas montrer quelles connexions reviennent avec celle-ci : rien n'a été approuvé. Mettez tafs à jour, puis dites oui à nouveau.",
		ListUnread:    "tafs n'a pas pu lire quelles connexions reviennent avec celle-ci : rien n'a été approuvé. Réessayez dans un instant.",
		WordsUnsigned: "Rien n'a été ajouté : cette approbation ne portait pas les mots affichés avec ces outils. Mettez à jour tafs, puis approuvez-les à nouveau.",
		NoTools:       "Il n'y a encore rien à approuver sur cette connexion : aucun outil n'a été choisi pour elle.",
		WithKey:       "Cette connexion s'approuve avec sa clé d'API, sur l'écran propre à la clé. Rien n'a été approuvé ici.",
		ProviderF:     "Pour vous reconnecter à %s, retirez cette connexion et connectez-la à nouveau. Rien n'a changé.",
		SharedSignIn:  "Cette connexion s'appuie sur la session d'une autre connexion. Reconnectez-vous sur celle-ci : chaque connexion qui l'utilise reçoit la nouvelle session. Rien n'a changé.",
		Connected:     "Cette connexion est déjà connectée. Rien n'a changé.",
		Removed:       "Cette connexion a été retirée, elle ne peut donc pas être approuvée. Connectez l'app à nouveau.",
		Failed:        "La configuration de cette connexion ne s'est pas terminée, elle ne peut donc pas être approuvée. Connectez l'app à nouveau.",
		Late:          "Le délai pour approuver cette connexion est passé, et sa session est en cours de retrait. Connectez l'app à nouveau.",
		NotNow:        "Cette connexion ne peut pas être approuvée dans son état actuel. Rien n'a été approuvé.",
	},
	"es": {
		NotThis:       "Esta aprobación no coincide con lo que esta conexión pide ahora, así que no se aprobó nada. Ábrela de nuevo para leer lo que pide.",
		UpdateApp:     "Esta versión de tafs no puede mostrar qué conexiones vuelven con esta, así que no se aprobó nada. Actualiza tafs y vuelve a decir que sí.",
		ListUnread:    "tafs no pudo leer qué conexiones vuelven con esta, así que no se aprobó nada. Inténtalo de nuevo en un momento.",
		WordsUnsigned: "No se añadió nada: esta aprobación no llevaba las palabras mostradas con estas herramientas. Actualiza tafs y vuelve a aprobarlas.",
		NoTools:       "Todavía no hay nada que aprobar en esta conexión: no se ha elegido ninguna herramienta para ella.",
		WithKey:       "Esta conexión se aprueba con su clave de API, en la pantalla propia de la clave. Aquí no se aprobó nada.",
		ProviderF:     "Para volver a iniciar sesión en %s, quita esta conexión y vuelve a conectarla. Nada cambió.",
		SharedSignIn:  "Esta conexión usa la sesión de otra conexión. Vuelve a iniciar sesión en esa: cada conexión que la usa recibe la nueva sesión. Nada cambió.",
		Connected:     "Esta conexión ya está conectada. Nada cambió.",
		Removed:       "Esta conexión se quitó, así que no se puede aprobar. Vuelve a conectar la app.",
		Failed:        "La configuración de esta conexión no terminó, así que no se puede aprobar. Vuelve a conectar la app.",
		Late:          "El plazo para aprobar esta conexión ha pasado y su sesión se está retirando. Vuelve a conectar la app.",
		NotNow:        "Esta conexión no se puede aprobar tal como está ahora. No se aprobó nada.",
	},
	"it": {
		NotThis:       "Questa approvazione non corrisponde a ciò che questo collegamento chiede ora, quindi non è stato approvato nulla. Riaprila per leggere cosa chiede.",
		UpdateApp:     "Questa versione di tafs non può mostrare quali collegamenti tornano con questo, quindi non è stato approvato nulla. Aggiorna tafs, poi di' di nuovo sì.",
		ListUnread:    "tafs non è riuscito a leggere quali collegamenti tornano con questo, quindi non è stato approvato nulla. Riprova tra un momento.",
		WordsUnsigned: "Non è stato aggiunto nulla: questa approvazione non conteneva le parole mostrate con questi strumenti. Aggiorna tafs, poi approvali di nuovo.",
		NoTools:       "Non c'è ancora nulla da approvare su questo collegamento: non è stato scelto alcuno strumento.",
		WithKey:       "Questo collegamento si approva con la sua chiave API, nella schermata della chiave. Qui non è stato approvato nulla.",
		ProviderF:     "Per accedere di nuovo a %s, rimuovi questo collegamento e collegalo di nuovo. Non è cambiato nulla.",
		SharedSignIn:  "Questo collegamento usa l'accesso di un altro collegamento. Accedi di nuovo su quello: ogni collegamento che lo usa riceve il nuovo accesso. Non è cambiato nulla.",
		Connected:     "Questo collegamento è già attivo. Non è cambiato nulla.",
		Removed:       "Questo collegamento è stato rimosso, quindi non può essere approvato. Collega di nuovo l'app.",
		Failed:        "La configurazione di questo collegamento non si è conclusa, quindi non può essere approvato. Collega di nuovo l'app.",
		Late:          "Il tempo per approvare questo collegamento è scaduto e il suo accesso viene revocato. Collega di nuovo l'app.",
		NotNow:        "Questo collegamento non può essere approvato così com'è ora. Non è stato approvato nulla.",
	},
	"pt": {
		NotThis:       "Esta aprovação não corresponde ao que esta ligação pede agora, por isso nada foi aprovado. Abra-a novamente para ler o que pede.",
		UpdateApp:     "Esta versão do tafs não consegue mostrar que ligações voltam com esta, por isso nada foi aprovado. Atualize o tafs e diga sim novamente.",
		ListUnread:    "O tafs não conseguiu ler que ligações voltam com esta, por isso nada foi aprovado. Tente novamente daqui a pouco.",
		WordsUnsigned: "Nada foi acrescentado: esta aprovação não trazia as palavras mostradas com estas ferramentas. Atualize o tafs e aprove-as novamente.",
		NoTools:       "Ainda não há nada a aprovar nesta ligação: não foi escolhida nenhuma ferramenta para ela.",
		WithKey:       "Esta ligação é aprovada com a sua chave de API, no ecrã próprio da chave. Nada foi aprovado aqui.",
		ProviderF:     "Para iniciar sessão novamente em %s, remova esta ligação e ligue-a novamente. Nada mudou.",
		SharedSignIn:  "Esta ligação usa a sessão de outra ligação. Inicie sessão novamente nessa: cada ligação que a usa recebe a nova sessão. Nada mudou.",
		Connected:     "Esta ligação já está ligada. Nada mudou.",
		Removed:       "Esta ligação foi removida, por isso não pode ser aprovada. Ligue a app novamente.",
		Failed:        "A configuração desta ligação não terminou, por isso não pode ser aprovada. Ligue a app novamente.",
		Late:          "O prazo para aprovar esta ligação terminou e a sua sessão está a ser retirada. Ligue a app novamente.",
		NotNow:        "Esta ligação não pode ser aprovada no estado em que está. Nada foi aprovado.",
	},
	"nl": {
		NotThis:       "Deze goedkeuring past niet bij wat deze koppeling nu vraagt, dus er is niets goedgekeurd. Open ze opnieuw om te lezen wat ze vraagt.",
		UpdateApp:     "Deze versie van tafs kan niet laten zien welke verbindingen met deze terugkomen, dus er is niets goedgekeurd. Werk tafs bij en zeg dan opnieuw ja.",
		ListUnread:    "tafs kon niet lezen welke verbindingen met deze terugkomen, dus er is niets goedgekeurd. Probeer het zo meteen opnieuw.",
		WordsUnsigned: "Er is niets toegevoegd: deze goedkeuring bevatte niet de woorden die bij deze tools werden getoond. Werk tafs bij en keur ze daarna opnieuw goed.",
		NoTools:       "Er is nog niets goed te keuren op deze koppeling: er zijn nog geen tools voor gekozen.",
		WithKey:       "Deze koppeling wordt goedgekeurd met haar API-sleutel, op het eigen scherm van de sleutel. Hier is niets goedgekeurd.",
		ProviderF:     "Om opnieuw in te loggen bij %s, verwijder je deze koppeling en koppel je ze opnieuw. Er is niets veranderd.",
		SharedSignIn:  "Deze koppeling gebruikt de login van een andere koppeling. Log daar opnieuw in: elke koppeling die hem gebruikt, krijgt de nieuwe login. Er is niets veranderd.",
		Connected:     "Deze koppeling is al gekoppeld. Er is niets veranderd.",
		Removed:       "Deze koppeling is verwijderd en kan dus niet worden goedgekeurd. Koppel de app opnieuw.",
		Failed:        "Het instellen van deze koppeling is niet afgerond, dus ze kan niet worden goedgekeurd. Koppel de app opnieuw.",
		Late:          "De tijd om deze koppeling goed te keuren is voorbij, en de login wordt ingetrokken. Koppel de app opnieuw.",
		NotNow:        "Deze koppeling kan zoals ze nu is niet worden goedgekeurd. Er is niets goedgekeurd.",
	},
	"pl": {
		NotThis:       "To zatwierdzenie nie odpowiada temu, o co to połączenie prosi teraz, więc niczego nie zatwierdzono. Otwórz je ponownie, aby przeczytać, o co prosi.",
		UpdateApp:     "Ta wersja tafs nie może pokazać, które połączenia wrócą razem z tym, więc nic nie zostało zatwierdzone. Zaktualizuj tafs, a potem zgódź się ponownie.",
		ListUnread:    "tafs nie mógł odczytać, które połączenia wrócą razem z tym, więc nic nie zostało zatwierdzone. Spróbuj ponownie za chwilę.",
		WordsUnsigned: "Niczego nie dodano: to zatwierdzenie nie zawierało słów pokazanych przy tych narzędziach. Zaktualizuj tafs, a potem zatwierdź je ponownie.",
		NoTools:       "W tym połączeniu nie ma jeszcze nic do zatwierdzenia: nie wybrano dla niego żadnych narzędzi.",
		WithKey:       "To połączenie zatwierdza się jego kluczem API, na osobnym ekranie klucza. Tutaj niczego nie zatwierdzono.",
		ProviderF:     "Aby zalogować się ponownie w %s, usuń to połączenie i połącz je ponownie. Nic się nie zmieniło.",
		SharedSignIn:  "To połączenie korzysta z logowania innego połączenia. Zaloguj się ponownie tam: każde połączenie, które z niego korzysta, dostanie nowe logowanie. Nic się nie zmieniło.",
		Connected:     "To połączenie jest już aktywne. Nic się nie zmieniło.",
		Removed:       "To połączenie zostało usunięte, więc nie można go zatwierdzić. Połącz aplikację ponownie.",
		Failed:        "Konfiguracja tego połączenia nie została ukończona, więc nie można go zatwierdzić. Połącz aplikację ponownie.",
		Late:          "Czas na zatwierdzenie tego połączenia minął, a jego logowanie jest wycofywane. Połącz aplikację ponownie.",
		NotNow:        "Tego połączenia nie można zatwierdzić w obecnym stanie. Niczego nie zatwierdzono.",
	},
}
