from datetime import timedelta

from brain.domain.facts import Fact
from brain.domain.profiles import Profile, compose_group_card, fallback_profile_text, should_refresh

from .contracts import make_fact
from .helpers import later


def test_cartao_so_regenera_com_fato_novo_e_depois_do_intervalo():
	# Sem nenhum fato ainda: nao gera
	assert should_refresh(None, current_facts_version=0, now=later(0)) is False
	# Primeiro fato, sem cartao ainda: gera imediatamente
	assert should_refresh(None, current_facts_version=1, now=later(0)) is True

	card = Profile(
		channel_id="c1",
		member_id="id-bruno",
		body="Bruno largou Elden Ring.",
		facts_version=1,
		updated_at=later(0),
	)
	# Mesmo facts_version: nao regenera mesmo depois de horas
	assert should_refresh(card, current_facts_version=1, now=later(120)) is False
	# Fato novo, mas dentro do intervalo de espera (30 min): espera
	assert should_refresh(card, current_facts_version=2, now=later(10), min_interval=timedelta(minutes=30)) is False
	# Fato novo e intervalo passou: regenera
	assert should_refresh(card, current_facts_version=2, now=later(31), min_interval=timedelta(minutes=30)) is True


def test_fallback_ordena_bordoes_e_relacoes_por_ultimo_e_respeita_teto():
	facts = [
		Fact("f1", "c1", "id-bruno", "bordao", "Bruno sempre fala 'é isso aí'.", "self", ("m1",), "c1:1", later(30)),
		Fact("f2", "c1", "id-bruno", "opiniao", "Bruno acha Elden Ring difícil.", "self", ("m2",), "c1:2", later(10)),
		Fact("f3", "c1", "id-bruno", "gosto", "Bruno adora café.", "other", ("m3",), "c1:3", later(20)),
	]
	text = fallback_profile_text(facts, max_chars=200)
	lines = text.splitlines()
	assert lines[0] == "- Bruno adora café. (segundo outro membro)"
	assert lines[1] == "- Bruno acha Elden Ring difícil."
	assert lines[2] == "- Bruno sempre fala 'é isso aí'."

	# Com teto menor, corta em linha inteira (bordao fica de fora)
	short = fallback_profile_text(facts, max_chars=80)
	assert "café" in short
	assert "é isso aí" not in short


def test_cartao_do_grupo_poe_as_licoes_primeiro_e_corta_o_resto_no_teto():
	lessons = [make_fact("l1", "Não chamar o Caio de Kaio.", kind="licao")]
	card = compose_group_card(lessons, "O grupo adora sextou. " * 40, max_chars=300)
	assert card.startswith("Correções feitas ao bot")
	assert card.index("Não chamar o Caio de Kaio.") < card.index("O grupo adora sextou.")
	assert len(card) <= 300


def test_cartao_do_grupo_sem_licao_e_so_o_corpo():
	assert compose_group_card([], "Sextou é sagrado.", max_chars=300) == "Sextou é sagrado."


def test_licao_substituida_nao_entra_no_cartao():
	old = make_fact("l1", "Chamar de Kaio.", kind="licao", status="superseded")
	assert compose_group_card([old], "", max_chars=300) == ""
