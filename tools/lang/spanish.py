#!/usr/bin/env python3
"""Build the spanish-a2 pack's notes.jsonl from the tables below.
Run: python3 tools/lang/spanish.py packs/spanish-a2"""
import json, os, re, sys, unicodedata

# topic: list of (spanish, english). Nouns carry their article.
VOCAB = {
    "people": [
        ("la madre", "mother"), ("el padre", "father"), ("el hermano", "brother"),
        ("la hermana", "sister"), ("el hijo", "son"), ("la hija", "daughter"),
        ("el abuelo", "grandfather"), ("la abuela", "grandmother"), ("el amigo", "friend"),
        ("el vecino", "neighbor"), ("el niño", "child | boy"), ("la mujer", "woman | wife"),
        ("el hombre", "man"), ("la gente", "people"), ("el jefe", "boss"),
    ],
    "food": [
        ("el pan", "bread"), ("el agua", "water"), ("la leche", "milk"), ("el huevo", "egg"),
        ("la manzana", "apple"), ("el queso", "cheese"), ("la carne", "meat"),
        ("el pescado", "fish (food)"), ("el pollo", "chicken"), ("el arroz", "rice"),
        ("la cerveza", "beer"), ("el vino", "wine"), ("la cena", "dinner"),
        ("el desayuno", "breakfast"), ("el almuerzo", "lunch"), ("la cuenta", "the bill | the check"),
        ("la cuchara", "spoon"), ("el cuchillo", "knife"), ("el tenedor", "fork"),
    ],
    "home": [
        ("la casa", "house"), ("la cocina", "kitchen"), ("el baño", "bathroom"),
        ("el dormitorio", "bedroom"), ("la puerta", "door"), ("la ventana", "window"),
        ("la mesa", "table"), ("la silla", "chair"), ("la cama", "bed"), ("la llave", "key"),
        ("el piso", "floor | apartment"), ("la calle", "street"),
    ],
    "places": [
        ("la ciudad", "city"), ("el pueblo", "town | village"), ("la playa", "beach"),
        ("el mercado", "market"), ("la tienda", "shop | store"), ("el banco", "bank"),
        ("el hospital", "hospital"), ("la escuela", "school"), ("la biblioteca", "library"),
        ("la iglesia", "church"), ("el parque", "park"), ("la estación", "station"),
        ("el aeropuerto", "airport"), ("la oficina", "office"), ("el campo", "countryside | field"),
    ],
    "travel": [
        ("el viaje", "trip | journey"), ("el billete", "ticket"), ("el tren", "train"),
        ("el avión", "plane"), ("el coche", "car"), ("la maleta", "suitcase"),
        ("el mapa", "map"), ("la habitación", "room"), ("la izquierda", "left"),
        ("la derecha", "right (direction)"), ("cerca", "near | close"), ("lejos", "far"),
    ],
    "time": [
        ("el día", "day"), ("la semana", "week"), ("el mes", "month"), ("el año", "year"),
        ("la hora", "hour"), ("hoy", "today"), ("mañana", "tomorrow"), ("ayer", "yesterday"),
        ("ahora", "now"), ("siempre", "always"), ("nunca", "never"), ("a veces", "sometimes"),
        ("temprano", "early"), ("tarde", "late"), ("la noche", "night"),
    ],
    "body": [
        ("la cabeza", "head"), ("la mano", "hand"), ("el pie", "foot"), ("el ojo", "eye"),
        ("la boca", "mouth"), ("el brazo", "arm"), ("la pierna", "leg"), ("el corazón", "heart"),
        ("el diente", "tooth"), ("la espalda", "back"),
    ],
    "verbs": [
        ("ser", "to be (permanent)"), ("estar", "to be (state or place)"), ("tener", "to have"),
        ("hacer", "to do | to make"), ("ir", "to go"), ("venir", "to come"), ("decir", "to say | to tell"),
        ("poder", "to be able to | can"), ("querer", "to want | to love"), ("saber", "to know (a fact)"),
        ("conocer", "to know (a person or place)"), ("ver", "to see"), ("dar", "to give"),
        ("hablar", "to speak | to talk"), ("comer", "to eat"), ("beber", "to drink"),
        ("vivir", "to live"), ("trabajar", "to work"), ("estudiar", "to study"),
        ("comprar", "to buy"), ("pagar", "to pay"), ("abrir", "to open"), ("cerrar", "to close"),
        ("empezar", "to begin | to start"), ("terminar", "to finish"), ("volver", "to return | to come back"),
        ("salir", "to leave | to go out"), ("llegar", "to arrive"), ("dormir", "to sleep"),
        ("pensar", "to think"), ("buscar", "to look for"), ("encontrar", "to find"),
        ("necesitar", "to need"), ("esperar", "to wait | to hope"), ("llamar", "to call"),
        ("escribir", "to write"), ("leer", "to read"), ("entender", "to understand"),
        ("ayudar", "to help"), ("gustar", "to please | to like"),
    ],
    "describing": [
        ("grande", "big"), ("pequeño", "small"), ("nuevo", "new"), ("viejo", "old"),
        ("bueno", "good"), ("malo", "bad"), ("caro", "expensive"), ("barato", "cheap"),
        ("fácil", "easy"), ("difícil", "difficult | hard"), ("rápido", "fast"), ("lento", "slow"),
        ("caliente", "hot (to the touch)"), ("frío", "cold"), ("cansado", "tired"),
        ("contento", "happy | pleased"), ("triste", "sad"), ("enfermo", "ill | sick"),
        ("ocupado", "busy"), ("lleno", "full"), ("vacío", "empty"), ("limpio", "clean"),
        ("sucio", "dirty"), ("bonito", "pretty | nice"), ("rojo", "red"), ("azul", "blue"),
        ("verde", "green"), ("amarillo", "yellow"), ("negro", "black"), ("blanco", "white"),
    ],
    "everyday": [
        ("el dinero", "money"), ("el trabajo", "work | job"), ("el libro", "book"),
        ("la ropa", "clothes"), ("el teléfono", "phone"), ("la pregunta", "question"),
        ("la respuesta", "answer"), ("el tiempo", "time | weather"), ("la lluvia", "rain"),
        ("el sol", "sun"), ("el perro", "dog"), ("el gato", "cat"), ("la música", "music"),
        ("la película", "film | movie"), ("el regalo", "present | gift"),
        ("por favor", "please"), ("gracias", "thank you"), ("de nada", "you're welcome"),
        ("lo siento", "I'm sorry"), ("¿cuánto cuesta?", "how much does it cost?"),
    ],
}

CLOZE = [  # text with one [[answer::hint]] gap, english, grammar point
    ("Ayer [[fui::ir]] al cine con mis amigos.", "Yesterday I went to the cinema with my friends.", "preterite"),
    ("La semana pasada [[comimos::comer, nosotros]] en un restaurante nuevo.", "Last week we ate at a new restaurant.", "preterite"),
    ("Mi hermana [[vivió::vivir]] en Madrid durante dos años.", "My sister lived in Madrid for two years.", "preterite"),
    ("¿[[Hablaste::hablar, tú]] con tu madre anoche?", "Did you talk to your mother last night?", "preterite"),
    ("Ellos [[llegaron::llegar]] tarde a la reunión.", "They arrived late to the meeting.", "preterite"),
    ("El año pasado [[hice::hacer]] un viaje a México.", "Last year I took a trip to Mexico.", "preterite"),
    ("Cuando era niño, [[jugaba::jugar]] en el parque todos los días.", "When I was a child, I played in the park every day.", "imperfect"),
    ("Mis abuelos [[vivían::vivir]] en el campo.", "My grandparents used to live in the countryside.", "imperfect"),
    ("Antes [[tenía::tener]] un perro muy grande.", "I used to have a very big dog.", "imperfect"),
    ("[[Hacía::hacer]] mucho frío cuando salimos.", "It was very cold when we went out.", "imperfect"),
    ("Mañana [[voy::ir]] a ir al mercado.", "Tomorrow I'm going to go to the market.", "ir-a"),
    ("¿Qué [[vas::ir, tú]] a hacer este fin de semana?", "What are you going to do this weekend?", "ir-a"),
    ("Hoy [[he::haber]] trabajado mucho.", "Today I have worked a lot.", "perfect"),
    ("¿[[Has::haber, tú]] visto mis llaves?", "Have you seen my keys?", "perfect"),
    ("Nunca hemos [[estado::estar]] en Argentina.", "We have never been to Argentina.", "perfect"),
    ("Mi casa [[es::ser]] pequeña pero bonita.", "My house is small but pretty.", "ser-estar"),
    ("La sopa [[está::estar]] muy caliente.", "The soup is very hot.", "ser-estar"),
    ("Mi padre [[es::ser]] médico.", "My father is a doctor.", "ser-estar"),
    ("¿Dónde [[está::estar]] la estación de tren?", "Where is the train station?", "ser-estar"),
    ("Hoy [[estoy::estar]] muy cansado.", "Today I am very tired.", "ser-estar"),
    ("A mí me [[gusta::gustar]] el café sin azúcar.", "I like coffee without sugar.", "gustar"),
    ("A mis hijos les [[gustan::gustar]] los perros.", "My children like dogs.", "gustar"),
    ("¿Te [[gusta::gustar]] bailar?", "Do you like to dance?", "gustar"),
    ("Salgo de casa [[a::preposition]] las ocho.", "I leave home at eight.", "prepositions"),
    ("Este regalo es [[para::por or para?]] ti.", "This present is for you.", "por-para"),
    ("Gracias [[por::por or para?]] tu ayuda.", "Thanks for your help.", "por-para"),
    ("Estudio español [[para::por or para?]] viajar a Perú.", "I study Spanish in order to travel to Peru.", "por-para"),
    ("Caminamos [[por::por or para?]] el parque.", "We walk through the park.", "por-para"),
    ("Tengo [[que::obligation]] trabajar mañana.", "I have to work tomorrow.", "obligation"),
    ("[[Hay::haber]] mucha gente en la playa.", "There are a lot of people on the beach.", "hay"),
    ("Mi hermano es más alto [[que::comparison]] yo.", "My brother is taller than me.", "comparisons"),
    ("Este libro es [[mejor::bueno, comparative]] que la película.", "This book is better than the film.", "comparisons"),
    ("¿[[Puedes::poder, tú]] ayudarme, por favor?", "Can you help me, please?", "present"),
    ("Nosotros [[queremos::querer]] comprar una casa.", "We want to buy a house.", "present"),
    ("Yo no [[sé::saber]] dónde está el banco.", "I don't know where the bank is.", "present"),
    ("¿[[Conoces::conocer, tú]] a mi amiga Laura?", "Do you know my friend Laura?", "present"),
    ("Ella [[duerme::dormir]] ocho horas cada noche.", "She sleeps eight hours every night.", "present"),
    ("Estoy [[leyendo::leer, gerund]] un libro muy interesante.", "I'm reading a very interesting book.", "progressive"),
    ("¿Qué estás [[haciendo::hacer, gerund]]?", "What are you doing?", "progressive"),
    ("Me [[levanto::levantarse]] a las siete todos los días.", "I get up at seven every day.", "reflexive"),
]

DAYS = ["lunes", "martes", "miércoles", "jueves", "viernes", "sábado", "domingo"]
MONTHS = ["enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto",
          "septiembre", "octubre", "noviembre", "diciembre"]

FACTS = [
    ("days-lowercase", "In Spanish, days of the week and months are written in lowercase: lunes, enero."),
    ("ser-estar", "Spanish has two verbs for \"to be\": ser for what something is (identity, origin, job), estar for how or where it is (state, location)."),
    ("inverted", "Spanish questions and exclamations open with an inverted mark: ¿Qué hora es? ¡Qué bien!"),
    ("el-agua", "Feminine nouns that start with a stressed \"a\" take el in the singular to avoid two \"a\" sounds together: el agua, but las aguas."),
]

def key(s):
    s = unicodedata.normalize("NFD", s.lower())
    s = "".join(c for c in s if unicodedata.category(c) != "Mn")
    s = re.sub(r"[^a-z0-9]+", "-", s).strip("-")
    return s

def main(out):
    notes, seen = [], set()
    def add(kind, fields, diff=None):
        k = fields["key"]
        assert k not in seen, k  # note ids are pack:key, unique across kinds
        seen.add(k)
        n = {"kind": "spanish-a2/" + kind, "fields": fields}
        if diff is not None:
            n["difficulty"] = diff
        notes.append(n)
    for topic, words in VOCAB.items():
        for es, en in words:
            accept = [es]
            m = re.match(r"^(el|la|los|las) (.+)$", es)
            if m:
                accept.append(m.group(2))
            q = es.strip("¿?")
            if q != es:
                accept.append(q)
            add("word", {"key": key(es), "word": es, "accept": accept, "meaning": en.replace(" | ", " / "), "topic": topic},
                0.2 if topic in ("verbs", "describing") else 0.0)
    for i, (text, en, point) in enumerate(CLOZE):
        add("sentence", {"key": "c%02d-%s" % (i + 1, point), "text": text, "english": en, "point": point}, 0.4)
    add("sequence", {"key": "o-days", "title": "Put the days of the week in order, starting with Monday", "items": DAYS})
    add("sequence", {"key": "o-months-1", "title": "Put these months in order", "items": MONTHS[:6]})
    add("sequence", {"key": "o-months-2", "title": "Put these months in order", "items": MONTHS[6:]})
    for k, text in FACTS:
        add("fact", {"key": "f-" + k, "text": text})
    add("link", {"key": "l-wikipedia-grammar", "title": "Spanish grammar on Wikipedia",
                 "url": "https://en.wikipedia.org/wiki/Spanish_grammar",
                 "why": "An overview of verbs, tenses and word order, good for seeing how the pieces fit."})
    with open(os.path.join(out, "notes.jsonl"), "w", encoding="utf-8") as f:
        for n in notes:
            f.write(json.dumps(n, ensure_ascii=False) + "\n")
    print(len(notes), "notes")

if __name__ == "__main__":
    main(sys.argv[1])
