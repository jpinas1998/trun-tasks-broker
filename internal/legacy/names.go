package legacy

// The tables of names. The Spanish words in this file are the only ones left in the code, and
// they have to stay as they are: they are what earlier versions wrote.

// Unknown is how an earlier trund answers a message with the new names.
const Unknown = "petición desconocida"

// keys are the JSON ones: of the messages between machines, of the local socket and of what is
// stored on disk. No two have the same new name: that way they can be read in both directions.
var keys = map[string]string{
	"a": "to", "a_la_vez": "at_once", "accion": "action", "actualizando": "updating", "adoptar": "adopt",
	"ajeno": "guest", "ajustes": "settings", "ajustes_de": "settings_from", "alta": "joined", "alta_a": "joined_to",
	"alta_de": "joined_from", "antes": "before", "aprobados": "passed", "apunte": "learned", "aqui": "here",
	"arq": "arch", "arranque": "startup", "aviso": "notice", "avisos": "notices", "baja": "removal", "borrar": "delete",
	"bueno": "good", "caduca": "expires", "cambios": "changes", "cancelado_desde": "cancelled_from",
	"capacidades": "capabilities", "carpeta": "folder", "carpetas": "folders", "ceder": "cede", "cerrado": "closed",
	"cierre": "turn", "clave": "key", "codigo": "code", "cola": "queue", "colores": "colours",
	"comando": "command_line", "comprueba": "recheck", "con": "with", "conectado": "connected",
	"confirmado": "confirmed", "copia": "copy", "copias": "copies", "corre": "running_job", "corren": "running_jobs",
	"cpu_hora": "cpu_hour", "cuando": "when", "cuerpo": "body", "dato": "datum", "de": "from", "deja": "leaves",
	"desde": "since", "deshecha": "undone", "despedidas": "farewells", "detalle": "detail", "dias": "days",
	"dias_copias": "copy_days", "dias_salidas": "log_days", "direcciones": "addresses", "directo": "direct",
	"disco_gb": "disk_gb", "distinta": "different", "ejecuciones": "runs", "en_curso": "running", "en_linea": "online",
	"encolado": "queued_at", "entran": "joining", "equipo": "peer", "equipos": "peers", "espera": "waits",
	"espera_media_s": "mean_wait_s", "estaban": "were", "estado": "state", "estrenado": "tried", "estreno": "first_run",
	"evita": "avoid", "exige": "needs", "fallidos": "failed", "fallos": "failures", "fallos_pct": "failures_pct",
	"falta": "missing", "falto": "was_missing", "fase": "phase", "ficha": "card", "fichero": "file", "filas": "rows",
	"flujo": "stream", "frenada": "held_back", "fuera": "away", "herramientas": "tools", "horas_cpu": "cpu_hours",
	"huella": "fingerprint", "inicio": "started_at", "instalador": "installer", "instalo": "did_install",
	"instantanea": "snapshot", "lado": "side", "lanzados": "launched", "latencia": "latency",
	"latencia_ms": "latency_ms", "limite": "limit", "limite_so": "os_limit", "limpieza": "cleanup", "linea": "line",
	"lineas": "lines", "maquina": "machine", "maquina_clave": "machine_key", "maquinas": "machines", "marca": "mark",
	"marcas": "marks", "mas": "more", "maximo": "maximum", "maximo_s": "max_s", "media_s": "mean_s",
	"medias": "partial", "mensaje": "message", "misma_wifi": "same_wifi", "modo": "mode", "motivo": "reason",
	"nace": "born", "no_recibe": "not_taking", "nodo": "node", "nombre": "name", "nucleos": "cores",
	"nucleos_concedidos": "cores_granted", "nucleos_en_uso": "cores_in_use", "nucleos_logicos": "logical_cores",
	"nucleos_pedidos": "cores_requested", "omitidos": "skipped", "orden": "order", "origen": "origin",
	"otros": "others", "pasado": "past", "pasados": "past_runs", "paso": "step", "pausa": "pause", "pausa_s": "pause_s",
	"pausada": "paused", "pedido": "request", "perfil": "profile", "persona": "person", "pide": "asks",
	"plataforma": "platform", "posicion": "position", "prefijo": "prefix", "presente": "introduction",
	"presupuesto": "budget", "primera": "first", "prohibir": "forbid", "protocolo": "protocol", "proyecto": "project",
	"puerto": "port", "que": "what", "queda": "stays", "quedan": "stay", "quien": "who", "raiz": "root",
	"ram_usada_gb": "ram_used_gb", "rangos": "ranges", "rechazo": "rejection", "recientes": "recent",
	"recorrido": "journey", "red": "network", "relanzado_de": "relaunched_from", "relanzar": "relaunch",
	"reloj": "clock", "repetible": "repeatable", "repetido": "repeated_from", "repetidor": "relay",
	"requiere": "requires", "salidas": "outputs", "secreto": "secret", "si": "yes", "sin_aqui": "not_here",
	"sin_relanzar": "no_relaunch", "sin_salida": "no_output", "sin_sesion": "no_session", "sistema": "system",
	"solo": "only", "su_espera": "own_wait", "suelto": "loose", "suma": "sum", "t_encolado": "t_queued",
	"t_fin": "t_end", "t_inicio": "t_start", "texto": "text", "tipo": "kind", "todo": "all", "trabajo": "job",
	"trabajos": "jobs", "turno": "place", "ultimo": "last", "uniones": "unions", "usa": "uses", "usada": "used",
	"usar": "use", "uso": "usage", "vistos": "seen", "vivo": "live", "vivos": "alive",
	"vuelta_a_local": "local_fallback", "yo": "self",
}

// anyKeys hold names that people or programs choose: what is inside is not a name of trun's.
var anyKeys = map[string]bool{"colours": true, "changes": true, "copies": true, "past_runs": true, "stay": true, "were": true, "avoid": true, "farewells": true}

var (
	states = map[string]string{"fallido": "failed", "cancelado": "cancelled", "cortado": "cut_off", "abandonado": "abandoned",
		"en_cola": "queued", "copiando": "copying", "instalando": "installing", "ejecutando": "running",
		"en_linea": "online", "frenada": "held_back", "caida": "down", "sin_usar": "unused", "otra_version": "other_version",
		"sin_trun": "no_trun", "apagado": "off", "vinculado": "linked", "sin_respuesta": "no_answer", "cerrado": "closed"}
	phases = map[string]string{"espera": "wait", "dado": "given", "copia": "copy", "dependencias": "dependencies", "ejecucion": "run", "corte": "cut", "falta": "missing", "nota": "note",
		"copiando": "copying", "instalando": "installing", "ejecutando": "running",
		"conectando": "connecting", "vinculando": "linking", "probando": "testing", "hecho": "done", "fallo": "failure"}
	why    = map[string]string{"no_esta": "not_there", "sin_conexion": "offline", "borrada": "deleted"}
	codes  = map[string]string{"no_esta": "not_there", "sin_conexion": "offline", "borrada": "deleted", "SIN_OTRO": "NO_OTHER"}
	runner = map[string]string{"interactivo": "interactive"}
)

// values are the words with a meaning of their own, by the new name of the key they are in.
var values = map[string]map[string]string{
	"state": states, "phase": phases, "code": codes, "no_output": why, "profile": runner, "runner": runner,
	"kind": {"inversa": "inverse", "trabajo": "job", "consulta": "query", "programa": "program",
		"cancela": "cancel", "apunte": "learned", "suelta": "release", "actualizate": "update", "no_actualizado": "not_updated", "probar": "retry",
		"sobra": "surplus", "limpia": "clean", "terminados": "finished", "dame": "give", "resumenes": "digests",
		"vinculado": "linked", "solicitud": "request", "desvinculado": "unlinked"},
	"t": {"latido": "heartbeat", "eco": "echo", "grupo": "group", "marca": "dial", "enterado": "understood", "baja": "removal", "mensaje": "message",
		"mirar": "look", "soy": "introduction", "vincular": "join", "acepto": "accept", "espera": "wait", "sigo": "still_here", "hecho": "joined",
		"accion": "action"},
	"action": {"vecinos": "neighbours", "previo": "preview", "responder": "answer", "deshacer": "undo", "cerrar_aviso": "close_notice", "desvincular": "unlink",
		"renombrar": "rename", "usar": "use", "orden": "order", "pausa": "pause", "actualizar": "update", "probar": "retry", "soltar": "release",
		"limpiar": "prune", "sobran": "surplus", "elegidos": "chosen", "limpieza": "cleanup", "aviso": "notice", "nucleos": "cores", "ajustar": "settings"},
	"what": {"detalle": "detail", "salida": "output", "buscar": "search", "bajar": "download", "seguir": "follow", "relanzar": "relaunch",
		"cancelar": "cancel", "subir": "bump", "nucleos": "cores", "sobran": "surplus", "aviso": "notice"},
	"mode":     {"orden": "order", "libre": "freest"},
	"reason":   {"desvinculado": "unlinked", "salida": "left", "deshecha": "undone", "reinstalado": "reinstalled"},
	"startup":  {"solo": "auto"},
	"cede":     {"discreto": "discreet", "potencia": "power"},
	"network":  {"wifi local": "local Wi-Fi"},
	"worktree": {"principal": "main"}, // the folder of the repository itself
}

// prefixes are the beginnings of a value: the rest is free text.
var prefixes = map[string][2]string{"origin": {"agente: ", "agent: "}}

// The settings files. Sections and keys share a table: no name is in both with two meanings.
var tomlKeys = map[string]string{
	"admision": "admission", "so": "os", "limpieza": "cleanup", "vigilante": "watchdog", "red": "network", "copia": "copy", "perfil": "profile",
	"proyecto": "project", "dependencias": "dependencies", "tarea": "task",
	"presupuesto": "budget", "concurrencia": "concurrency", "espera_equipo_s": "machine_wait_s",
	"mac_politica": "mac_policy", "linux_politica": "linux_policy", "hilos_blas_a_uno": "one_blas_thread",
	"activo": "active", "lista_blanca": "allow_list", "puerto": "port",
	"patrones": "patterns", "nucleos": "cores", "remoto": "remote", "requiere": "requires", "vuelta_a_local": "local_fallback",
	"salidas": "outputs", "repetir": "repeat", "descripcion": "summary", "se_quedan": "stay_here", "nombre": "name", "instalar": "install", "incluir": "include",
}

var tomlValues = map[string]map[string]string{
	"local_fallback": {"permitir": "allow", "prohibir": "forbid", "avisar": "warn"},
	"profile":        runner,
}

// files of the state folder.
var files = [][2]string{
	{"clave", "key"}, {"instalador", "installer"}, {"grupo.json", "group.json"}, {"grupo.antes.json", "group.before.json"}, {"grupo.roto.json", "group.broken.json"},
	{"avisos.json", "notices.json"}, {"equipos.json", "machines.json"}, {"limpieza.json", "cleanup.json"}, {"proyectos.json", "projects.json"}, {"sesiones.json", "sessions.json"},
	{"config.valida.toml", "config.valid.toml"}, {"config.leida.json", "config.seen.json"}, {"bin/versiones.json", "bin/versions.json"},
}

// inStores are the notes trun keeps inside each copy of the code.
var inStores = [][2]string{{"instalado", "installed"}, {"dependencias.json", "dependencies.json"}, {"refs/trun/ultimo", "refs/trun/last"}}
