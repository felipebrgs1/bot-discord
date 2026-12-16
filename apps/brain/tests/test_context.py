from brain.domain.context import (
	ContextSection,
	SectionBudget,
	assemble,
	extract_mentioned_ids,
)


def test_secao_que_estoura_o_orcamento_e_cortada_em_linha_inteira():
	section = ContextSection(
		kind="facts",
		header="[o que você sabe sobre o assunto]",
		lines=(
			"- Bruno acha Elden Ring difícil.",
			"- Bruno joga Terraria às sextas com o grupo.",
			"- Bruno odeia spoiler de série nova.",
		),
	)
	result = assemble([section], budget=SectionBudget(facts=115, total=500))
	assert "- Bruno acha Elden Ring difícil." in result.text
	assert "- Bruno joga Terraria às sextas com o grupo." in result.text
	assert "spoiler" not in result.text
	assert result.text.endswith("com o grupo.")
	assert result.sections[0].kind == "facts"
	assert result.sections[0].chars <= 115


def test_fato_que_ja_esta_no_cartao_nao_repete():
	card = ContextSection(
		kind="mentioned_profile",
		header="[perfil de Bruno, citado na mensagem]",
		lines=("Largou Elden Ring no segundo chefe e prefere jogos coop.",),
	)
	facts = ContextSection(
		kind="facts",
		header="[o que você sabe sobre o assunto]",
		lines=(
			"- Largou Elden Ring no segundo chefe.",
			"- Bruno disse em 2026-11-03 que adora Hollow Knight.",
		),
	)
	result = assemble([card, facts])
	assert "Hollow Knight" in result.text
	assert result.text.count("Largou Elden Ring no segundo chefe") == 1


def test_episodio_que_ja_esta_na_conversa_recente_nao_entra():
	episode = ContextSection(
		kind="episodes",
		header="[conversa antiga parecida, 2026-10-12]",
		lines=("Bruno: tentei o Hollow Knight, desisti", "Ana: normal kkkk"),
	)
	result = assemble([episode], recent_texts=["Bruno: tentei o Hollow Knight, desisti"])
	assert result.text == ""
	assert result.sections == ()


def test_secao_vazia_nao_aparece():
	sections = [
		ContextSection(kind="speaker_profile", header="[perfil de Ana]", lines=()),
		ContextSection(kind="facts", header="[o que você sabe sobre o assunto]", lines=("   ",)),
		ContextSection(kind="mentioned_profile", header="[perfil de Bruno, citado na mensagem]", lines=("Joga coop.",)),
	]
	result = assemble(sections)
	assert "[perfil de Ana]" not in result.text
	assert "[o que você sabe sobre o assunto]" not in result.text
	assert result.text == "[perfil de Bruno, citado na mensagem]\nJoga coop."
	assert [(s.kind, s.chars) for s in result.sections] == [("mentioned_profile", len(result.text))]


def test_extrai_citados_por_id_e_nome_sem_falso_positivo_de_substring():
	members = [
		("id-ana", ("Ana",)),
		("id-bruno", ("Bruno", "Brunão")),
		("id-caio", ("Caio",)),
	]
	# "banana" nao deve casar com "Ana"
	found = extract_mentioned_ids(
		"comprei banana pro Brunão jogar hoje",
		members,
		exclude_ids={"id-caio"},
		explicit_ids=("id-caio",),
		max_mentioned=2,
	)
	assert found == ["id-bruno"]

	# Mencao explicita tem prioridade e respeita teto de 2
	found2 = extract_mentioned_ids(
		"falei com o Bruno e com a Ana",
		members,
		explicit_ids=("id-caio",),
		max_mentioned=2,
	)
	assert found2 == ["id-caio", "id-ana"] or found2 == ["id-caio", "id-bruno"]
	assert len(found2) == 2
	assert found2[0] == "id-caio"
