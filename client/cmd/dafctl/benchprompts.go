package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// promptSet is what every task of a benchmark gets. Two results can be compared only when their sets are the same, so a
// set never changes: a change of its texts or settings is a new version, and a test holds the sums of the present ones.
type promptSet struct {
	Name        string   `json:"name"`
	Version     int      `json:"version"`
	MaxTokens   int      `json:"maxTokens"`
	Temperature float64  `json:"temperature"`
	Prompts     []string `json:"prompts"`
}

// sum is the SHA-256 of everything in the set.
func (s *promptSet) sum() string {
	raw, _ := json.Marshal(s)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

const shortAnswer, longAnswer = 128, 512 // the most tokens of an answer

// The texts are made up for this purpose.
var promptSets = []promptSet{
	{Name: "short-en", Version: 1, MaxTokens: shortAnswer, Prompts: []string{
		"Answer in one sentence. The office moves to the second floor on 3 March. The old rooms are emptied a week earlier, and the phones work in both places until the end of the month. When must the old rooms be empty?",
		"Answer in one sentence. The printer on the first floor takes only A4 paper. The one in the lobby takes A4 and A3, but it prints in black only. Which printer do you use for an A3 drawing, and what is its limit?",
		"Answer in one sentence. A van drives 180 kilometres with 15 litres of fuel. How many litres does it need for 300 kilometres?",
		"Answer in one sentence. The meeting agreed that Team North writes the offer, Team South checks the prices and the offer is sent on Friday. What does Team South do?",
		"Answer in one sentence. Why is it a good idea to try out a backup by restoring it?",
		"Answer in one word: positive, neutral or negative. \"The delivery came a day late, but the driver called in advance and everything was in order. We will order again.\"",
	}},
	{Name: "short-fi", Version: 1, MaxTokens: shortAnswer, Prompts: []string{
		"Vastaa yhdellä virkkeellä. Toimisto muuttaa toiseen kerrokseen 3. maaliskuuta. Vanhat huoneet tyhjennetään viikkoa aiemmin, ja puhelimet toimivat molemmissa paikoissa kuun loppuun asti. Milloin vanhojen huoneiden pitää olla tyhjät?",
		"Vastaa yhdellä virkkeellä. Ensimmäisen kerroksen tulostimeen sopii vain A4-paperi. Aulan tulostimeen sopivat A4 ja A3, mutta se tulostaa vain mustavalkoisena. Kummalla tulostimella tulostat A3-piirustuksen, ja mikä on sen rajoitus?",
		"Vastaa yhdellä virkkeellä. Pakettiauto ajaa 180 kilometriä 15 litralla polttoainetta. Montako litraa se tarvitsee 300 kilometriin?",
		"Vastaa yhdellä virkkeellä. Kokouksessa sovittiin, että pohjoinen tiimi kirjoittaa tarjouksen, eteläinen tiimi tarkistaa hinnat ja tarjous lähetetään perjantaina. Mitä eteläinen tiimi tekee?",
		"Vastaa yhdellä virkkeellä. Miksi varmuuskopio kannattaa kokeilla palauttamalla se?",
		"Vastaa yhdellä sanalla: myönteinen, neutraali tai kielteinen. \"Toimitus tuli päivän myöhässä, mutta kuljettaja soitti etukäteen ja kaikki oli kunnossa. Tilaamme uudestaan.\"",
	}},
	{Name: "long-en", Version: 1, MaxTokens: longAnswer, Prompts: []string{
		"Write instructions of about 400 words for a new employee: how to keep passwords safe, how to recognise a suspicious email, and what to do when something has gone wrong.",
		"Write a plan of about 400 words for moving an office of twenty people to another building in six weeks. Go through the weeks one by one.",
		"Explain in about 400 words, to somebody who is not a technician, how a computer network in a small office works: the router, the switch, the wireless network and the file server.",
		"Write a report of about 400 words on a made-up customer survey. Most customers were happy with the service and the prices, but the delivery times varied. End with three suggestions.",
	}},
	{Name: "long-fi", Version: 1, MaxTokens: longAnswer, Prompts: []string{
		"Kirjoita uudelle työntekijälle noin 300 sanan ohje: miten salasanat pidetään turvassa, miten epäilyttävän sähköpostin tunnistaa ja mitä tehdään, kun jotain on mennyt pieleen.",
		"Kirjoita noin 300 sanan suunnitelma, jolla kahdenkymmenen hengen toimisto muuttaa toiseen rakennukseen kuudessa viikossa. Käy viikot läpi yksi kerrallaan.",
		"Selitä noin 300 sanalla ihmiselle, joka ei ole teknikko, miten pienen toimiston tietoverkko toimii: reititin, kytkin, langaton verkko ja tiedostopalvelin.",
		"Kirjoita noin 300 sanan raportti keksitystä asiakaskyselystä. Useimmat asiakkaat olivat tyytyväisiä palveluun ja hintoihin, mutta toimitusajat vaihtelivat. Päätä raportti kolmeen ehdotukseen.",
	}},
}

func setNames() string {
	var names []string
	for _, s := range promptSets {
		names = append(names, s.Name)
	}
	return strings.Join(names, ", ")
}

// document is the work of --kind cpu: a page of 1 MB, without a model.
func document() *promptSet {
	return &promptSet{Name: "html-page", Version: 1, Prompts: []string{
		"<h1>Report</h1>" + strings.Repeat("<h2>Part</h2><p>The <b>meeting</b> decided to renew the agreement &amp; the budget of 2027.</p><ul><li>One</li><li>Two</li></ul>\n", 8000)}}
}
