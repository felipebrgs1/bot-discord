from dataclasses import replace
from typing import Any

from brain.domain.episodes import Episode, Message
from brain.domain.facts import (
	Fact,
	FactCandidate,
	ReconcileDecision,
	apply_decision,
	validate_candidates,
)

from .helpers import later, msg


def make_episode(*messages: Message) -> Episode:
	return Episode(channel_id="c1", messages=messages)


def existing_fact(**over: Any) -> Fact:
	base = Fact(
		id="f1",
		channel_id="c1",
		subject_id="id-bruno",
		kind="habito",
		statement="Bruno joga LoL todo dia.",
		source="self",
		evidence=("c1-m1",),
		episode_key="c1:1",
		observed_at=later(0),
		status="active",
	)
	return replace(base, **over)


def test_fato_de_quem_nao_falou_no_episodio_e_descartado():
	ep = make_episode(msg(1, 0, "gosto muito de café", "ana"))
	candidates = [
		FactCandidate(
			subject_id="id-bruno",
			kind="gosto",
			statement="Bruno gosta de café.",
			source="self",
			evidence=("c1-m1",),
		),
		FactCandidate(
			subject_id="id-ana",
			kind="gosto",
			statement="Ana gosta muito de café.",
			source="self",
			evidence=("c1-m1",),
		),
	]
	valid = validate_candidates(candidates, ep)
	assert [c.subject_id for c in valid] == ["id-ana"]


def test_fato_other_aceita_pessoa_citada_no_episodio_e_descarta_quem_nao_foi_citado():
	ep = make_episode(msg(1, 0, "o Bruno largou Elden Ring no segundo chefe", "ana"))
	known = {"id-bruno": ["Bruno"], "id-caio": ["Caio"]}
	candidates = [
		FactCandidate(
			subject_id="id-bruno",
			kind="opiniao",
			statement="Bruno largou Elden Ring no segundo chefe.",
			source="other",
			evidence=("c1-m1",),
		),
		FactCandidate(
			subject_id="id-caio",
			kind="opiniao",
			statement="Caio largou Elden Ring.",
			source="other",
			evidence=("c1-m1",),
		),
	]
	valid = validate_candidates(candidates, ep, known_members=known)
	assert [(c.subject_id, c.source) for c in valid] == [("id-bruno", "other")]


def test_bot_nunca_e_dono_de_fato():
	ep = make_episode(
		msg(1, 0, "eu amo Elden Ring", "elmatadore", from_bot=True),
		msg(2, 1, "elmatadore é muito engraçado", "ana"),
	)
	candidates = [
		FactCandidate(
			subject_id="id-elmatadore",
			kind="gosto",
			statement="Elmatadore ama Elden Ring.",
			source="self",
			evidence=("c1-m1",),
		),
		FactCandidate(
			subject_id="id-elmatadore",
			kind="opiniao",
			statement="Elmatadore é engraçado.",
			source="other",
			evidence=("c1-m2",),
		),
	]
	assert validate_candidates(candidates, ep, known_members={"id-elmatadore": ["Elmatadore"]}) == []


def test_evidencia_fora_do_episodio_invalida_o_fato():
	ep = make_episode(
		msg(1, 0, "não gostei de Elden Ring", "bruno"),
		msg(2, 1, "kkkk normal", "elmatadore", from_bot=True),
	)
	candidates = [
		FactCandidate(
			subject_id="id-bruno",
			kind="opiniao",
			statement="Bruno não gostou de Elden Ring.",
			source="self",
			evidence=("c1-m999",),
		),
		FactCandidate(
			subject_id="id-bruno",
			kind="opiniao",
			statement="Bruno não gostou de Elden Ring.",
			source="self",
			evidence=("c1-m2",),
		),
		FactCandidate(
			subject_id="id-bruno",
			kind="opiniao",
			statement="Bruno não gostou de Elden Ring.",
			source="self",
			evidence=(),
		),
	]
	assert validate_candidates(candidates, ep) == []


def test_kind_desconhecido_frase_longa_ou_sem_nome_e_descartado():
	ep = make_episode(msg(1, 0, "larguei o jogo", "bruno"))
	candidates = [
		FactCandidate("id-bruno", "fofoca", "Bruno largou o jogo.", "self", ("c1-m1",)),
		FactCandidate("id-bruno", "opiniao", "Largou o jogo.", "self", ("c1-m1",)),
		FactCandidate("id-bruno", "opiniao", "Bruno " + "a" * 200, "self", ("c1-m1",)),
		FactCandidate("id-bruno", "opiniao", "Bruno largou o jogo.", "self", ("c1-m1",)),
	]
	valid = validate_candidates(candidates, ep)
	assert len(valid) == 1
	assert valid[0].statement == "Bruno largou o jogo."


def test_update_em_id_que_nao_foi_mostrado_ao_modelo_e_descartado():
	ep = make_episode(msg(10, 50, "parei com o LoL de vez", "bruno"))
	candidates = [FactCandidate("id-bruno", "habito", "Bruno parou com o LoL.", "self", ("c1-m10",))]
	shown = [existing_fact(id="f1")]
	decision = ReconcileDecision(candidate_index=0, action="update", target_fact_id="f-inventado")
	plan = apply_decision(decision, candidates, shown, episode=ep, new_id=lambda: "f-novo")
	assert plan.upsert == ()
	assert plan.supersede == ()


def test_supersede_mantem_o_antigo_com_status_trocado():
	ep = make_episode(msg(10, 50, "larguei o LoL de vez", "bruno"))
	candidates = [FactCandidate("id-bruno", "habito", "Bruno largou o LoL de vez.", "self", ("c1-m10",))]
	old = existing_fact(id="f1", statement="Bruno joga LoL todo dia.")
	decision = ReconcileDecision(candidate_index=0, action="supersede", target_fact_id="f1")
	plan = apply_decision(decision, candidates, [old], episode=ep, new_id=lambda: "f2")
	assert len(plan.supersede) == 1
	assert plan.supersede[0].id == "f1"
	assert plan.supersede[0].status == "superseded"
	assert plan.supersede[0].statement == "Bruno joga LoL todo dia."
	assert len(plan.upsert) == 1
	assert plan.upsert[0].id == "f2"
	assert plan.upsert[0].status == "active"
	assert plan.upsert[0].statement == "Bruno largou o LoL de vez."
	assert plan.upsert[0].observed_at == later(50)


def test_update_valido_preserva_id_e_junta_evidencias():
	ep = make_episode(msg(10, 50, "jogo LoL todo dia a noite", "bruno"))
	candidates = [FactCandidate("id-bruno", "habito", "Bruno joga LoL todo dia à noite.", "self", ("c1-m10",))]
	old = existing_fact(id="f1", evidence=("c1-m1",))
	decision = ReconcileDecision(
		candidate_index=0,
		action="update",
		target_fact_id="f1",
		statement="Bruno joga LoL todo dia à noite.",
	)
	plan = apply_decision(decision, candidates, [old], episode=ep, new_id=lambda: "f2")
	assert plan.supersede == ()
	assert len(plan.upsert) == 1
	updated = plan.upsert[0]
	assert updated.id == "f1"
	assert updated.status == "active"
	assert updated.statement == "Bruno joga LoL todo dia à noite."
	assert updated.evidence == ("c1-m1", "c1-m10")


def test_add_e_noop():
	ep = make_episode(msg(10, 50, "adoro Hollow Knight", "bruno"))
	candidates = [FactCandidate("id-bruno", "gosto", "Bruno adora Hollow Knight.", "self", ("c1-m10",))]
	added = apply_decision(
		ReconcileDecision(candidate_index=0, action="add"), candidates, [], episode=ep, new_id=lambda: "f9"
	)
	assert len(added.upsert) == 1
	assert added.upsert[0].id == "f9"
	assert added.upsert[0].kind == "gosto"
	assert added.supersede == ()

	noop = apply_decision(
		ReconcileDecision(candidate_index=0, action="noop"), candidates, [], episode=ep, new_id=lambda: "f10"
	)
	assert noop.upsert == ()
	assert noop.supersede == ()


def test_o_que_e_do_grupo_fica_com_o_dono_do_grupo_e_so_com_tipo_de_grupo():
	ep = make_episode(msg(1, 0, "sextou é sagrado, ninguém marca nada sexta", "ana"))
	candidates = [
		FactCandidate("group:c1", "piada_interna", "Sextou é sagrado no grupo.", "other", ("c1-m1",)),
		# tipo de pessoa no dono do grupo, e o contrario
		FactCandidate("group:c1", "gosto", "O grupo gosta de sexta.", "other", ("c1-m1",)),
		FactCandidate("id-ana", "piada_interna", "Ana tem uma piada interna.", "self", ("c1-m1",)),
		# grupo de outro canal
		FactCandidate("group:c2", "combinado", "Sexta é sagrada.", "other", ("c1-m1",)),
	]
	valid = validate_candidates(candidates, ep)
	assert [(c.subject_id, c.kind) for c in valid] == [("group:c1", "piada_interna")]


def test_fato_do_grupo_sem_evidencia_humana_e_descartado():
	ep = make_episode(msg(1, 0, "sextou", "ana"), msg(2, 1, "sextou é sagrado", "bot", from_bot=True))
	candidate = FactCandidate("group:c1", "combinado", "Sextou é sagrado.", "other", ("c1-m2",))
	assert validate_candidates([candidate], ep) == []


def test_licao_so_vale_para_o_dono_bot_e_sem_exigir_nome_de_pessoa():
	ep = make_episode(msg(1, 0, "não é Kaio, é Caio, para de errar", "ana"))
	candidates = [
		FactCandidate("bot", "licao", "Não chamar o Caio de Kaio.", "other", ("c1-m1",)),
		FactCandidate("id-ana", "licao", "Ana corrigiu o bot.", "self", ("c1-m1",)),
		FactCandidate("bot", "gosto", "O bot gosta de Caio.", "other", ("c1-m1",)),
	]
	valid = validate_candidates(candidates, ep)
	assert [(c.subject_id, c.kind) for c in valid] == [("bot", "licao")]


def test_extrator_nao_pode_criar_fato_legado():
	ep = make_episode(msg(1, 0, "gosto de café", "ana"))
	candidate = FactCandidate("id-ana", "gosto", "Ana gosta de café.", "legacy", ("c1-m1",))
	assert validate_candidates([candidate], ep) == []
