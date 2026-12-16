from brain.domain.episodes import segment

from .helpers import later, msg


def test_silencio_maior_que_o_intervalo_fecha_o_episodio():
	messages = [msg(1, 0), msg(2, 5), msg(3, 60), msg(4, 62)]
	episodes, open_tail = segment(messages, now=later(63))
	assert [(e.first_seq, e.last_seq) for e in episodes] == [(1, 2)]
	assert [m.seq for m in open_tail] == [3, 4]


def test_conversa_parada_ha_mais_que_o_intervalo_tambem_fecha():
	episodes, open_tail = segment([msg(1, 0), msg(2, 5)], now=later(120))
	assert [(e.first_seq, e.last_seq) for e in episodes] == [(1, 2)]
	assert open_tail == []


def test_conversa_em_andamento_fica_aberta():
	episodes, open_tail = segment([msg(1, 0), msg(2, 5)], now=later(10))
	assert episodes == []
	assert [m.seq for m in open_tail] == [1, 2]


def test_episodio_longo_e_quebrado_no_teto_de_mensagens():
	messages = [msg(i, i * 0.1) for i in range(1, 8)]
	episodes, open_tail = segment(messages, now=later(1), max_messages=3)
	assert [(e.first_seq, e.last_seq) for e in episodes] == [(1, 3), (4, 6)]
	assert [m.seq for m in open_tail] == [7]


def test_episodio_longo_e_quebrado_no_teto_de_caracteres():
	messages = [msg(1, 0, "a" * 60), msg(2, 1, "b" * 60), msg(3, 2, "c" * 60)]
	episodes, _ = segment(messages, now=later(300), max_chars=150)
	assert [(e.first_seq, e.last_seq) for e in episodes] == [(1, 2), (3, 3)]


def test_episodio_guarda_inicio_fim_e_quem_falou_sem_contar_bot():
	messages = [
		msg(1, 0, author="ana"),
		msg(2, 1, author="elmatadore", from_bot=True),
		msg(3, 2, author="bruno"),
		msg(4, 3, author="ana"),
	]
	(episode,), _ = segment(messages, now=later(300))
	assert episode.channel_id == "c1"
	assert episode.started_at == later(0)
	assert episode.ended_at == later(3)
	assert episode.participants == ("id-ana", "id-bruno")


def test_transcricao_tem_uma_linha_por_mensagem_e_pula_mensagem_vazia():
	messages = [msg(1, 0, "alguém viu o trailer?", "bruno"), msg(2, 1, "  ", "ana"), msg(3, 2, "vi,\nficou bom", "ana")]
	(episode,), _ = segment(messages, now=later(300))
	assert episode.transcript == "Bruno: alguém viu o trailer?\nAna: vi, ficou bom"


def test_episodio_so_de_bot_nao_vale_indexar():
	(only_bot,), _ = segment([msg(1, 0, "cadê vocês?", "elmatadore", from_bot=True)], now=later(300))
	(with_human,), _ = segment([msg(1, 0, "oi")], now=later(300))
	assert only_bot.worth_indexing is False
	assert with_human.worth_indexing is True


def test_chave_do_episodio_e_estavel():
	(episode,), _ = segment([msg(7, 0), msg(8, 1)], now=later(300))
	assert episode.key == "c1:7"
