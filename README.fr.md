# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

E/S asynchrones sur les réseaux et les fichiers en Go sous Linux.

[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | **Français**

## Vue d’ensemble

Le paquet `urex` est une bibliothèque Go qui s’appuie sur `io_uring` sous Linux pour créer des services TCP et UDP et effectuer des entrées-sorties asynchrones sur des fichiers.

Imaginez un serveur qui reçoit une commande par ligne. Un client n’a envoyé que la moitié de sa commande, un autre attend une réponse et un troisième vient de se connecter. Une seule goroutine peut servir les trois clients. Elle exécute la boucle d’événements de `Runtime`, qui soumet les opérations d’E/S au noyau et appelle vos gestionnaires à mesure que ces opérations se terminent.

Commencez par un gestionnaire d’écho qui renvoie les octets reçus. Ajoutez un middleware pour les regrouper en lignes, puis définissez un protocole qui répond à une commande à la fois sur chaque connexion. La boucle d’événements reste la même.

La clé d’un capteur peut arriver en plusieurs fragments et la mesure peut changer pendant que le serveur attend de pouvoir répondre. Dans le [service de recherche](#lancer-le-service-de-recherche), le serveur utilise [tempo](https://code.hybscloud.com/tempo) pour reconnaître une requête complète et ne consulte la mesure qu’une fois. Si l’écriture doit attendre, [kont](https://code.hybscloud.com/kont) garde en attente l’envoi de la réponse initiale. Avant chaque tentative, [cove](https://code.hybscloud.com/cove) vérifie que le client est toujours autorisé à la recevoir.

Pour piloter directement chaque opération sur un fichier ou un socket, utilisez [`Backend`](#choisir-une-api-des).

[Serveur d’écho TCP](#un-serveur-décho-tcp) · [Paquets UDP](#messages-tcp-et-paquets-udp) · [Lecture de fichiers](#lire-un-fichier) · [Exemples par tâche](examples/README.md)

## Installation

Ces exemples nécessitent Go 1.27 ou ultérieur et Linux 6.18 ou ultérieur avec `io_uring` activé. Consultez les [plateformes prises en charge](#plateformes-prises-en-charge) pour vérifier votre architecture et la limite de mémoire verrouillable.

Si vous avez déjà un module Go, exécutez `go get code.hybscloud.com/urex`. Pour suivre les exemples depuis le début, ouvrez deux terminaux sur la même machine. Réservez le premier au serveur et le second au client. Dans le terminal du serveur, créez un module pour les exemples.

```sh
mkdir echo
cd echo
go mod init example.com/echo
go get code.hybscloud.com/urex
```

## Un serveur d’écho TCP

Un serveur d’écho vous renvoie ce que vous tapez. Dans le répertoire `echo`, enregistrez l’[exemple complet](examples/echo/README.md#run-the-server) dans `main.go`. Copiez tout le fichier, y compris les imports. Les deux fonctions suivantes illustrent le fonctionnement du serveur.

```go
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := serve(ctx); err != nil && err != context.Canceled {
		log.Fatal(err)
	}
}

func serve(ctx context.Context) error {
	echo := urex.NewEchoHandler(nil)
	return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
}
```

`main` transmet un contexte à `serve` pour que vous puissiez arrêter le serveur avec Ctrl+C. Avec `NewEchoHandler(nil)`, `ListenAndServe` crée le moteur d’exécution et l’associe au gestionnaire.

**Terminal du serveur** — Lancez le programme depuis `echo`. Le serveur attend les connexions sur le port `9000` de votre machine (`127.0.0.1`) sans rien afficher.

```sh
go run .
```

**Terminal du client** — Utilisez netcat pour OpenBSD (`nc`) comme client TCP. Il envoie ce que vous tapez au serveur et affiche la réponse.

```sh
nc 127.0.0.1 9000
```

Tapez `hello` et appuyez sur Entrée. La plupart des terminaux affichent `hello` deux fois. La première ligne correspond à votre saisie et la seconde à la réponse du serveur.

Laissez ce client connecté. Ouvrez un troisième terminal, exécutez la même commande `nc`, tapez `world` et appuyez sur Entrée. Seul le nouveau client reçoit `world` en retour. Appuyez sur Ctrl+C dans le terminal du serveur pour fermer les deux connexions. Si `nc` attend encore une saisie dans un terminal client, appuyez aussi sur Ctrl+C dans ce terminal.

### Comment le serveur traite une connexion

1. Quand un client se connecte, le moteur accepte la connexion et appelle `HandleAccept` avec un identifiant de type `Conn`.
2. À l’arrivée des données, `HandleData` reçoit le même `Conn` et une tranche d’octets. Le gestionnaire d’écho passe ces deux arguments à `Runtime.Send` et rend la main à la boucle, qui peut alors servir d’autres clients.
3. Une fois l’écriture locale terminée, le moteur appelle `HandleWritten` avec l’identifiant de connexion et le nombre d’octets écrits. Le client peut continuer à envoyer des données sur la même connexion.

La boucle d’événements exécute une seule fonction de rappel à la fois. Limitez le travail de chacune pour que la boucle puisse servir les autres clients. [Événements des gestionnaires](handler.go)

## Des octets aux messages

Supposons que vous vouliez compter les lignes envoyées par les clients. Compter les appels à `HandleData` reviendrait à compter les lectures TCP. Une lecture peut fournir uniquement `"he"` et la suivante `"llo\n"`. Ensemble, elles forment une ligne. Ici, `\n` représente le saut de ligne envoyé quand vous appuyez sur Entrée.

Placez un décodeur de lignes entre le socket et le gestionnaire. C’est le rôle du *middleware* dans cet exemple. Dans `main.go`, ajoutez `"fmt"` aux imports. Conservez `main` et la signature de `serve`. Remplacez uniquement le corps de `serve` par ce code.

```go
echo := urex.NewEchoHandler(nil)
var lines int
mux := new(urex.ServeMux)
mux.OnData(func(context.Context, urex.Conn, []byte) { lines++ })
mux.Handle(echo)
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(mux, splitLines)

err := urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
fmt.Printf("lines=%d\n", lines)
return err
```

`splitLines` accumule les octets jusqu’à ce que `LineBoundary` trouve un saut de ligne. `urex.Apply` place cette étape avant `ServeMux`, qui appelle les gestionnaires dans leur ordre d’inscription. Pour chaque ligne complète, le compteur augmente d’abord d’une unité, puis le gestionnaire d’écho renvoie la ligne avec le saut de ligne final.

Voici comment TCP pourrait livrer `hello`, une ligne vide et `bye`. La deuxième lecture termine `hello`, fournit la ligne vide et laisse `"by"` en attente de la lecture suivante.

| Octets lus en une fois | Lignes transmises au multiplexeur | Total |
|---|---|---|
| `"he"` | Aucune pour l’instant | 0 |
| `"llo\n\nby"` | `"hello\n"` et `"\n"` | 2 |
| `"e\n"` | `"bye\n"` | 3 |

Relancez `go run .` et reconnectez-vous avec `nc 127.0.0.1 9000`. Tapez `hello` et appuyez sur Entrée. Appuyez de nouveau sur Entrée pour envoyer une ligne vide. Tapez enfin `bye` et appuyez sur Entrée. Après les trois réponses, appuyez sur Ctrl+C dans le terminal du serveur. C’est là que vous verrez `lines=3`. Si le client attend encore une saisie, appuyez aussi sur Ctrl+C dans son terminal. [Serveur avec compteur](docs/middleware/README.md#count-and-echo-lines) · [Formats des messages](docs/middleware/README.md#matching-the-wire-format)

## D’une fonction de rappel à un protocole

Chaque ligne devient maintenant une requête. Le serveur transforme `hello` en `HELLO`, envoie la réponse et attend la ligne suivante. Cette suite d’opérations constitue le *protocole*. Conservez le décodeur de lignes et changez le traitement de chaque ligne.

Dans `main.go`, retirez `"fmt"` si vous l’avez ajouté pour le compteur. Importez `"bytes"` et [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont), puis remplacez à nouveau le corps de `serve`.

```go
upper := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
})
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(upper, splitLines)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
```

Relancez le serveur avec `go run .` et reconnectez-vous avec `nc 127.0.0.1 9000`. Tapez `hello` puis `bye` en appuyant sur Entrée après chaque ligne. Gardez la connexion ouverte pour lire `HELLO` et `BYE`. `bye` est une requête comme les autres. Quand vous avez terminé, appuyez sur Ctrl+C dans le terminal du serveur, puis dans celui du client s’il attend encore une saisie.

`EffRequestReplyProtocol` reçoit une ligne, lui applique `bytes.ToUpper`, envoie le résultat et attend la ligne suivante. Pour personnaliser la réponse, fournissez votre propre fonction de type `func([]byte) []byte`. [Exemple de dialogue](examples/request-reply/README.md)

`NewEffHandler` appelle la fonction une fois par connexion. `conn` identifie le client. La fonction renvoie un [`kont.Eff`](https://code.hybscloud.com/kont) qui décrit la suite des opérations. Pendant qu’une connexion attend la fin d’une opération d’E/S, la boucle peut en servir une autre.

Une seule lecture peut renvoyer les deux lignes ensemble, sous la forme `"hello\nbye\n"`. Si la deuxième ligne arrive avant la fin de l’écriture locale de `"HELLO\n"`, `EffHandler` en place une copie dans la file d’attente. Dès que `HandleWritten` relance le protocole, la ligne est disponible pour la prochaine réception. [Mise en attente des données](effhandler_internal_test.go)

### Essayer le protocole sans socket

Dans un test, vous pouvez jouer le rôle du moteur d’exécution. Donnez `"hello\n"` au protocole, examinez la réponse qu’il veut envoyer, puis indiquez-lui que les six octets ont été écrits. Le dernier est le saut de ligne. Utilisez `1` comme identifiant de connexion fictif.

[`kont.Reify`](https://code.hybscloud.com/kont) transforme le protocole en une expression que vous pouvez exécuter pas à pas. [`kont.StepExpr`](https://code.hybscloud.com/kont) avance jusqu’à la première réception. Le résultat `recv` est une *suspension*. Elle conserve l’opération en attente et le code à exécuter lorsque vous lui fournirez le résultat.

Créez `protocol_test.go` à côté de `main.go`. Déclarez `package main` et importez `"bytes"`, `"fmt"`, [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) et `"code.hybscloud.com/urex"`. Placez le code suivant dans `func Example()`.

```go
protocol := urex.EffRequestReplyProtocol(1, bytes.ToUpper)
_, recv := kont.StepExpr(kont.Reify(protocol))

_, send := recv.Resume([]byte("hello\n"))
reply := send.Op().(urex.SendDataOp).Data
fmt.Printf("%q\n", reply)

_, next := send.Resume(len(reply))
fmt.Printf("%T\n", next.Op())
next.Discard()
// Output:
// "HELLO\n"
// urex.RecvDataOp
```

Dans `echo`, exécutez `go test -run '^Example$' .`. Go compare les deux lignes produites au commentaire `// Output:`. Si elles correspondent, le test affiche `ok`.

Le premier appel à `Resume` fournit les octets que le client enverrait. `send.Op()` vous permet d’examiner l’écriture prévue. Le second appel à `Resume` fournit le nombre d’octets écrits. Le programme affiche le type de l’opération suivante pour que vous puissiez vérifier que le serveur est de nouveau prêt à recevoir.

| Appel | Étape suivante du protocole | Sortie attendue |
|---|---|---|
| `recv.Resume([]byte("hello\n"))` | Préparer la réponse en majuscules. | `"HELLO\n"` |
| `send.Resume(len(reply))` | Attendre la ligne suivante. | `urex.RecvDataOp` |

Une suspension ne peut reprendre qu’une fois. Ici, chaque appel à `Resume` renvoie une nouvelle suspension. Le test s’arrête après une réponse, donc `next.Discard()` abandonne la réception en attente. [Tests du protocole](protocol_test.go)

### Un seul échange par connexion

Pour fermer la connexion après une seule réponse, précisez dans le protocole ce qui suit l’écriture. Cette version renvoie le premier bloc d’octets reçu, qui peut ne contenir qu’une partie d’une ligne.

Dans `main.go`, gardez l’import de [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) et retirez `"bytes"` si vous l’aviez ajouté pour la conversion en majuscules. Remplacez le corps de `serve` par ce code.

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`RecvBind` transmet à la fonction les octets reçus. `SendThen` attend la fin de l’écriture locale avant d’exécuter `PerformClose`.

Relancez le serveur avec `go run .`. Dans le terminal du client, envoyez un octet avec netcat pour OpenBSD.

```sh
printf 'x' | nc 127.0.0.1 9000 | wc -c
```

`printf` envoie un seul octet, `x`, sans saut de ligne. Le serveur renvoie cet octet et ferme la connexion. À la fin de la réponse, `wc -c` affiche le nombre d’octets reçus, `1`. Relancez la commande pour vérifier que le serveur accepte toujours de nouvelles connexions. [Renvoyer un bloc puis fermer](examples/effect-protocol/README.md)

Vous pouvez suivre la même démarche pour décrire les deux côtés de l’échange. [Client et serveur](examples/client-dual/README.md) · [Sessions locales](examples/session-workflow/README.md)

<a name="design-principles"></a>

## Choisir une API d’E/S

Jusqu’ici, `ListenAndServe` pilotait la boucle d’événements. En interne, `urex` suit le [modèle Proactor](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf). Vous soumettez une opération et traitez son résultat plus tard. Ce résultat prend la forme d’une *notification de fin d’opération*. Choisissez comment vous souhaitez la recevoir.

| API | Utilisation |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | Traitez les connexions, les paquets et les événements d’horloge dans des fonctions de rappel. Le moteur gère les sockets qu’il accepte. |
| [`Backend`](agents/surfaces/backend.md) | Soumettez des opérations individuelles, comme la lecture d’un fichier, et associez chaque résultat à sa requête grâce à un jeton. |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | Laissez une boucle [`takt.Loop`](https://code.hybscloud.com/takt) reprendre un calcul suspendu dès que son opération d’E/S se termine. [Exemple d’exécution](examples/runner/README.md) |
| [`StreamBackend`](agents/surfaces/stream.md) | Abonnez-vous une fois pour recevoir une suite d’événements, comme les connexions successives sur un socket en écoute. |

### Piloter votre propre boucle

Créez un moteur avec `NewRuntime`, ouvrez un socket en écoute avec `Listen` et lancez la boucle avec `Run`. Côté client TCP, `Connect` amorce la connexion et `HandleConnect` vous permet d’envoyer la première requête. Avec l’API TCP par défaut, `RegisterTimer` peut déclencher des appels périodiques à `HandleTicked` pour afficher le nombre de requêtes reçues.

Si votre application possède déjà une boucle d’événements, appelez `Start` une fois, puis `Poll` à chaque tour. En l’absence d’activité, `Poll` renvoie [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox). Profitez-en pour effectuer une autre tâche ou patientez avant le prochain appel. Pour terminer, appelez `Shutdown` dans la même goroutine. [Pilotage manuel](examples/discard/README.md) · [Politiques de connexion](docs/policy.md)

### Messages TCP et paquets UDP

Pour envoyer des messages binaires sur TCP, `Framed` fait précéder chaque charge utile de sa longueur au format `framer.BinaryStream`. Le destinataire sait ainsi où se termine un message et où commence le suivant. Si votre protocole définit son propre codage, `ByteStream` vous donne directement accès aux octets. Dans les deux cas, le serveur peut répondre après que le client a terminé ses envois. [Échange de trames](examples/native-framed/README.md) · [Flux d’octets](docs/transports.md#raw-streams)

Un capteur peut envoyer une mesure par paquet UDP. Chaque datagramme conserve ses limites et son adresse d’origine. La fonction `DatagramOptions.OnPacket` reçoit un `PacketView`. Si vous nommez ce paramètre `view`, vous pouvez lire la charge utile avec `view.Bytes()` et identifier l’expéditeur avec `view.Info().Peer`. Pour conserver le paquet après le retour de la fonction, appelez `Retain`, puis rendez le tampon emprunté avec `Return` une fois le traitement terminé.

Créez le gestionnaire de paquets avec `NewDatagrams`, installez son `Middleware()` avant de créer le moteur, puis passez à `BindFD` un socket UDP déjà lié à une adresse. Si l’appel réussit, le moteur prend en charge le socket. [Configuration UDP](docs/transports.md#addressed-datagrams) · [Échange de paquets](examples/README.md#observe-packet-boundaries)

### Lire un fichier

Supposons que vous parcouriez un fichier et souhaitiez de temps en temps consulter des données situées plus loin. Avec `Backend`, vous pouvez lire à un emplacement précis sans déplacer le curseur de la lecture séquentielle.

Partez du début d’un fichier contenant `abcdefghijklmnop`. Soumettez une opération `ReadOp` à la fois avec un tampon de quatre octets. Avec un `Offset` de `-1`, la lecture commence à la position courante et la fait avancer. Les autres valeurs valides désignent une position en octets à partir de zéro au début du fichier. À la troisième lecture, allez directement au `m` à la position `12`. La prochaine lecture séquentielle commencera toujours au `i`.

| `Offset` | Octets lus | Prochaine position de lecture séquentielle |
|---|---|---|
| `-1` | `abcd` | 4 |
| `-1` | `efgh` | 8 |
| `12` | `mnop` | 8 |
| `-1` | `ijkl` | 12 |

Conservez le jeton que renvoie `Backend.Submit` lorsque l’opération est acceptée. Passez une tranche non vide à `Backend.Poll(completions)`. En l’absence d’activité, cet appel renvoie `(0, nil)`. S’il renvoie `(n, nil)`, cherchez dans `completions[:n]` le résultat dont le champ `Completion.Token` correspond au jeton.

Gardez le fichier ouvert et laissez le tampon intact jusqu’à la fin de la lecture. Vérifiez le champ `Err` du résultat avant d’utiliser `Value.Res` comme nombre d’octets lus. [Exemples de lecture et d’écriture](operation_test.go) · [Durée de vie des ressources](agents/INDEX.md)

## Répondre après la fin du flux d’entrée

Le serveur qui traite les lignes reconnaît la fin de chaque requête au saut de ligne. Le [serveur TCP avec contrôle d’autorisation](examples/guarded-runtime/README.md#follow-one-reply) attend exactement deux octets suivis de la fin de l’entrée (EOF). Le client envoie les deux octets `07 35` (en hexadécimal), ferme la connexion en écriture et continue à lire. `ByteStream` signale séparément les données et la fin de l’entrée. Le serveur peut ainsi vérifier la longueur avant d’inverser les bits du second octet et de répondre `07 ca`.

Utilisons ces deux octets pour identifier un capteur. Pour la clé `07 35`, nous voulons obtenir une mesure de 42. Il faut aussi pouvoir distinguer une mesure nulle d’un capteur inconnu. La réponse consacre un octet à l’état et un autre à la mesure.

### Lancer le service de recherche

1. Créez un dossier `lookup` dans `echo`. Copiez-y les fichiers [`main.go`](examples/guarded-runtime/main.go) et [`reply.go`](examples/guarded-runtime/reply.go) du serveur avec contrôle d’autorisation. Laissez le fichier `main.go` du serveur d’écho à sa place.
2. Ouvrez `lookup/reply.go` et repérez `prepareReply`. Remplacez toute l’affectation qui commence par `worker :=`, y compris la fonction anonyme jusqu’à la fermeture `})`, par la seule ligne [`worker := sess.ExprRecvBind(lookup)`](https://code.hybscloud.com/sess).
3. Ajoutez le code suivant à la fin de `lookup/reply.go`, en dehors des fonctions existantes. La table contient deux mesures. Quand `ok` vaut vrai, le premier octet de la réponse vaut zéro et le second contient la mesure.

```go
var readings = map[[2]byte]byte{
	{0x07, 0x35}: 42,
	{0x07, 0x36}: 0,
}

func lookup(key [2]byte) kont.Expr[struct{}] {
	reply := [2]byte{1, 0}
	if value, ok := readings[key]; ok {
		reply = [2]byte{0, value}
	}
	return sess.ExprSendThen(reply, sess.ExprCloseDone(struct{}{}))
}
```

Arrêtez le serveur précédent avec Ctrl+C. Dans le terminal du serveur, lancez le service de consultation depuis `echo`.

```sh
go run ./lookup -listen 127.0.0.1:9000
```

Exécutez cette commande dans le terminal du client. `printf` interprète les séquences d’échappement octales `\007` et `\065` et envoie deux octets qui s’écrivent `07 35` en hexadécimal. L’option `-N` de netcat pour OpenBSD ferme la connexion en écriture pour signaler au serveur que la clé est complète. `od` affiche la réponse en hexadécimal. [Manuel de netcat pour OpenBSD](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

Vous devriez voir `00 2a`. Le premier octet, `00`, indique que la clé existe. Le second, `2a`, représente 42 en hexadécimal.

Le serveur s’arrête après une requête. Pour essayer chaque ligne du tableau, relancez-le et modifiez uniquement la deuxième séquence d’échappement octale (`\065`) dans la commande du client. Chaque essai utilise une nouvelle connexion.

| Seconde séquence d’échappement | Clé | Réponse | Signification |
|---|---|---|---|
| `\065` | `07 35` | `00 2a` | La mesure vaut 42 (`2a` en hexadécimal). |
| `\066` | `07 36` | `00 00` | La mesure vaut zéro. |
| `\067` | `07 37` | `01 00` | La clé est absente. |

### Comment la mesure parvient au client

Le service est prêt. Les trois extraits suivants vous permettent de suivre le traitement de `07 35` dans le code que vous avez déjà, du premier octet à la réponse `00 2a`.

#### Reconnaître une clé complète

Une lecture peut s’arrêter après le premier octet. Même après en avoir reçu deux, le serveur doit savoir si un troisième va suivre. `OnData` signale les octets reçus et `OnEnd` la fin de l’entrée. Dans [`reply.go`](examples/guarded-runtime/reply.go), [`tempo.Both`](https://code.hybscloud.com/tempo) transmet chaque événement à deux observateurs. L’un retient la clé et l’autre indique si le client a fini d’écrire. Voici comment reproduire une requête qui arrive en deux temps.

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07})
h = observeBytes(h, []byte{0x35})
h = h.Step(inputEvent{end: true})
```

Chaque appel à `Step` renvoie l’état suivant. `h.Observe()` donne accès aux deux observations. Dans l’exemple suivant, `input.Left` contient la clé et sa longueur, et `input.Right` indique si l’entrée est terminée.

| Événement | Octets de la clé reçus | Entrée terminée | Étape suivante |
|---|---|---|---|
| Première lecture | `07` | Non | Attendre le second octet. |
| Deuxième lecture | `07 35` | Non | Attendre la fin du flux pour confirmer la longueur. |
| Fin du flux d’entrée (EOF) | `07 35` | Oui | Rechercher la mesure. |

Lire `07 35` en une fois donne la même observation que lire les deux octets séparément. Le serveur conserve la clé, sa longueur et l’indicateur de fin de flux. Le moteur peut libérer chaque bloc d’entrée dès le retour de `OnData`.

#### Préparer la réponse une seule fois

Dans `wireReply.prepareReply`, `front` et `worker` font partie du même programme Go et échangent des valeurs localement avec [sess](https://code.hybscloud.com/sess). `front` envoie la clé et attend une réponse. `worker` reçoit la clé, appelle `lookup` et renvoie le résultat.

```go
input := h.Observe()
if !input.Right || input.Left.length != 2 {
	return nil
}
front := sess.ExprSendThen(input.Left.bytes, sess.ExprRecvBind(sess.ExprCloseDone[[2]byte]))
worker := sess.ExprRecvBind(lookup)
r.body, _ = sess.RunExpr(front, worker)
_, pending := takt.Step(kont.ExprPerform(r))
return pending
```

[`sess.RunExpr`](https://code.hybscloud.com/sess) exécute cet échange et place `00 2a` dans `r.body`. Le client attend toujours. [`kont.ExprPerform(r)`](https://code.hybscloud.com/kont) décrit l’écriture sur le socket et [`takt.Step`](https://code.hybscloud.com/takt) s’arrête juste avant son exécution. Le serveur conserve cette étape dans `pending`.

Dans l’exemple de conversion en majuscules, vous avez fourni un nombre d’octets pour reprendre l’envoi. Ici, la suspension qui représente l’écriture en attente est de type [`*kont.Suspension[*urex.Receipt]`](https://code.hybscloud.com/kont). Le calcul reprend avec un reçu dès que le moteur accepte la réponse.

#### Vérifier l’autorisation à chaque tentative

La mesure est fixée, mais l’autorisation du client peut changer. Chaque fois que la [boucle d’événements](examples/guarded-runtime/main.go) appelle `replyWriter.offer`, `policy.Local` lit l’autorisation actuelle. Si le client a toujours accès à la mesure, [`cove.CheckSuspensionExpr`](https://code.hybscloud.com/cove) associe cette autorisation à l’écriture en attente dans `view`. Le code chargé de l’écriture passe aussitôt `view` à [`takt.AdvanceSuspension`](https://code.hybscloud.com/takt) dans la même goroutine.

```go
grant, live := policy.Local(w.endpoint)
if !live {
	return nil, pending, urex.ErrClosed
}
view, allowed := cove.CheckSuspensionExpr(*grant, pending, cove.ExprAtom(func(g bool) bool { return g }))
if !allowed {
	return nil, pending, nil
}
receipt, next, err := takt.AdvanceSuspension(w, view)
return receipt, next.Suspension, err
```

Le composant chargé de l’écriture emprunte un tampon avec `ByteStream.Borrow`, y copie la réponse, scelle l’enregistrement avec `Commit` et le transmet à `TrySend`. Dès que l’enregistrement est accepté, [takt](https://code.hybscloud.com/takt) reprend le calcul avec le reçu. Le serveur appelle `receipt.Observe()` dans la boucle pour connaître le résultat de l’écriture et le nombre d’octets écrits.

Si l’unique tampon de sortie est occupé, `Borrow` renvoie [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox). Le serveur conserve `pending` et vérifie à nouveau l’autorisation à la tentative suivante. Si elle est toujours valable, il obtient une nouvelle vue `view` de la même écriture sans relancer la recherche.

Supposons que la mesure passe de 42 à 43 pendant l’attente. Si l’autorisation reste valable, le client reçoit `00 2a`, la valeur initiale de 42. Si l’autorisation a été révoquée avant la nouvelle tentative, le serveur abandonne l’écriture en attente et le client atteint la fin du flux sans recevoir de réponse. [Changements d’autorisation et nouvelles tentatives](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait)

### Vérifier deux fois la même écriture

Vous pouvez essayer les deux décisions sans lancer le serveur. Créez `lookup/lookup_test.go` à côté de `reply.go`. Déclarez `package main` et importez `"fmt"`, [`"code.hybscloud.com/tempo"`](https://code.hybscloud.com/tempo) et [`"code.hybscloud.com/cove"`](https://code.hybscloud.com/cove). Placez ce code dans `func Example()`.

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07, 0x35})
h = h.Step(inputEvent{end: true})

var r wireReply
pending := r.prepareReply(h)
defer pending.Discard()

allow := cove.ExprAtom(func(grant bool) bool { return grant })
for _, grant := range []bool{true, false} {
	_, ok := cove.CheckSuspensionExpr(grant, pending, allow)
	fmt.Printf("% x %t\n", r.body, ok)
}
// Output:
// 00 2a true
// 00 2a false
```

Depuis `echo`, exécutez `go test -run '^Example$' ./lookup`. Le premier contrôle autorise l’écriture et le second la refuse. Tous deux voient `00 2a`. Le contrôle laisse l’écriture en attente, ce qui permet d’effectuer deux vérifications avant de l’abandonner une seule fois. Dans le serveur, un appel réussi à `TrySend` transfère l’enregistrement au moteur d’exécution. Révoquer l’autorisation ensuite ne peut plus annuler cette écriture.

## Attribuer des places aux joueurs

Le [service de répartition des joueurs](examples/match/README.md) illustre la construction d’une application avec ces API. Un joueur demande une place dans un groupe de salles. [`dispatch`](dispatch/example_test.go) associe le code ou le chemin de la requête à une action. [`lobby`](lobby) choisit une salle et enregistre l’attribution.

[`lobby.NewWithPolicy`](lobby/example_test.go) vous permet de choisir comment répartir les joueurs. Vous pouvez par exemple privilégier la salle ouverte la moins occupée.

Lorsqu’un joueur rejoint une salle, les autres joueurs peuvent le voir apparaître sans que personne ne se déplace. [`interest`](interest/examples/scene/README.md) calcule ce que voit chaque joueur. [Suivre une requête à travers deux boucles TCP](examples/lobbytcp/README.md) · [Comparer les vues des joueurs](examples/testdata/roomview/README.md)

### Une règle d’invitation

Le premier joueur peut entrer librement. Tant qu’au moins une place est occupée dans l’ensemble des salles, les nouveaux arrivants doivent avoir une invitation. Dans [`ExampleRequireEffects`](lobby/example_test.go), seul le joueur 9 en a une.

| Joueur | Places occupées avant la demande | Vérification de l’invitation | Sortie de l’exemple |
|---|---|---|---|
| 7 | 0 | Inutile | `7 true` |
| 8 | 1 | Aucune invitation | `8 false` |
| 9 | 1 | Invitation reçue | `9 true` |

Le joueur 8 n’a pas obtenu de place. Une seule place est donc occupée quand le joueur 9 demande à entrer.

Avec [tempo](https://code.hybscloud.com/tempo), `lobby.History` met à jour le nombre de places occupées à chaque changement d’affectation confirmé. Une expression [kont](https://code.hybscloud.com/kont) lit ce nombre et demande si le joueur a une invitation uniquement quand une place est occupée. Le gestionnaire reçoit une vue [`cove.View`](https://code.hybscloud.com/cove) qui associe la question à la candidature en cours et lui permet de vérifier l’identifiant du joueur.

### Réessayer après la perte d’une réponse

Supposons que la requête 1 utilise le code `0x2101` et que le serveur renvoie `PoolFull`. La réponse se perd et une place se libère. Le client peut renvoyer la requête 1 avec le chemin équivalent `/match/fill`. Si le joueur est toujours autorisé, la même session reçoit la décision initiale `PoolFull`. Une nouvelle requête portant le numéro de séquence 2 peut obtenir la place. [Identité d’une requête](examples/match/README.md#retry-under-another-name)

## Tampons et reprises d’envoi

`HandleData` vous prête le tampon d’entrée le temps du rappel. Pour une écriture TCP non vide, `Runtime.Send` copie les octets qu’il accepte. Vous pouvez réutiliser votre propre tampon d’envoi dès le retour de l’appel.

Utilisez `HandleWritten` pour compter les octets écrits localement. Pour savoir quand le destinataire a traité un message, demandez-lui de renvoyer un accusé de réception après traitement.

Le signal `ErrWouldBlock` de [iox](https://code.hybscloud.com/iox) indique que l’opération doit attendre. Pour savoir qui doit réessayer, vérifiez si l’appel a déjà accepté les octets.

| Appel | Résultat | Suite à donner |
|---|---|---|
| `Runtime.Send` | `nil` | Le moteur a mis l’écriture en file d’attente ou l’a soumise au noyau. `HandleWritten` vous signale sa fin. |
| `Runtime.Send` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | Le moteur a accepté les octets. Tant que la connexion reste ouverte, `Poll` réessaie de soumettre l’écriture. Un nouvel envoi de votre part risque de la dupliquer. |
| `Runtime.Send` | `ErrSendQueueFull` | Le moteur a refusé les données avant de les copier. Si leur taille ne dépasse pas `MaxPendingSendBytes`, réessayez après `HandleWritten` sur cette connexion et vérifiez le résultat. Fractionnez les envois plus volumineux. |
| `ByteStream.Borrow` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | Vous n’avez pas encore obtenu de tampon d’écriture. Gardez les données et redemandez un tampon dès que de la place se libère. |

Le gestionnaire d’écho fourni signale `ErrSendQueueFull` à `HandleError` et abandonne le bloc concerné. Pour réessayer dans votre propre gestionnaire, gardez une copie des données dans un tampon de taille limitée avant de quitter `HandleData`.

Avec `ByteStream` ou `Framed`, appelez `Borrow` pour obtenir un tampon, remplissez-le et appelez `Commit` pour sceller un `Record`. Si `TrySend` échoue, l’enregistrement reste à votre charge. Vous pouvez réessayer dès que les conditions le permettent ou le rendre avec `Record.Return`.

Lorsque `TrySend` réussit, le moteur prend en charge l’enregistrement et renvoie un `Receipt`. Appelez `Observe` à chaque tour de boucle. Quand `Done` et `Released` sont tous deux vrais, vérifiez le résultat final (`Err`) et le nombre d’octets de charge utile écrits (`Written`). Appelez `Receipt.Return` même si l’écriture a échoué. [Reçus d’envoi](docs/native.md#output) · [Réessayer une écriture](agents/skills/retry-a-write.md)

## Plateformes prises en charge

Les architectures prises en charge sont amd64, arm64, riscv64 et loong64. Sur arm64, la compilation par défaut exige FEAT_LSE2. Pour la production et les mesures de performance, utilisez le compilateur Go doté des intrinsèques `atomix`, qui insère les opérations atomiques au point d’appel. [Versions du compilateur](https://github.com/hayabusa-cloud/go/releases)

Par défaut, chaque anneau enregistre 64 Mio de tampons. Fixez la limite de mémoire verrouillable (`RLIMIT_MEMLOCK`) de façon à couvrir les tampons et les files d’attente du noyau pour tous les anneaux actifs sous le même compte. [Exemples de dimensionnement et mesures de performance](docs/performance.md#locked-memory)

Le projet s’inspire de [sox](https://code.hybscloud.com/sox).

## Licence

[Licence MIT](LICENSE).

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
