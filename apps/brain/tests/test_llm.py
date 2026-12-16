import json

import httpx
import pytest
from pydantic import ValidationError

from brain.adapters.llm import OpenRouterFactExtractor, OpenRouterFactReconciler, OpenRouterProfileWriter
from brain.application.ports import MemberEntry
from brain.domain.episodes import Episode
from brain.domain.facts import Fact, FactCandidate, ReconcileDecision, ValidFactCandidate

from .helpers import later, msg


def chat_response(content: str, *, status: int = 200) -> httpx.Response:
	return httpx.Response(
		status,
		json={
			"id": "chatcmpl-1",
			"object": "chat.completion",
			"created": 1700000000,
			"model": "test/model",
			"choices": [
				{
					"index": 0,
					"message": {"role": "assistant", "content": content},
					"finish_reason": "stop",
				}
			],
		},
	)


async def test_extrator_envia_transcricao_e_devolve_candidatos_estruturados():
	seen_bodies: list[dict[str, object]] = []

	def handler(request: httpx.Request) -> httpx.Response:
		assert request.url.path.endswith("/chat/completions")
		assert request.headers["authorization"] == "Bearer chave-or"
		seen_bodies.append(json.loads(request.content))
		return chat_response(
			json.dumps(
				{
					"facts": [
						{
							"subject_id": "id-bruno",
							"kind": "opiniao",
							"statement": "Bruno acha Elden Ring difícil demais.",
							"source": "self",
							"evidence": ["c1-m1"],
						}
					]
				}
			)
		)

	async with httpx.AsyncClient(transport=httpx.MockTransport(handler)) as http:
		extractor = OpenRouterFactExtractor(
			base_url="https://openrouter.test/api/v1",
			model="z-ai/glm-5.3-flash",
			api_key="chave-or",
			http_async_client=http,
		)
		episode = Episode(channel_id="c1", messages=(msg(1, 0, "Elden Ring é difícil demais", "bruno"),))
		members = [
			MemberEntry(
				channel_id="c1",
				author_id="id-bruno",
				display_name="Bruno",
				names=("Bruno",),
				last_seen=later(0),
			)
		]
		candidates = await extractor.extract(episode, members)

	assert candidates == [
		FactCandidate(
			subject_id="id-bruno",
			kind="opiniao",
			statement="Bruno acha Elden Ring difícil demais.",
			source="self",
			evidence=("c1-m1",),
		)
	]
	assert len(seen_bodies) == 1
	assert seen_bodies[0]["model"] == "z-ai/glm-5.3-flash"


async def test_extrator_com_resposta_malformada_vira_erro():
	def handler(_request: httpx.Request) -> httpx.Response:
		return chat_response("nao e json valido")

	async with httpx.AsyncClient(transport=httpx.MockTransport(handler)) as http:
		extractor = OpenRouterFactExtractor(
			base_url="https://openrouter.test/api/v1",
			model="z-ai/glm-5.3-flash",
			api_key="chave-or",
			http_async_client=http,
		)
		episode = Episode(channel_id="c1", messages=(msg(1, 0, "oi", "bruno"),))
		with pytest.raises((ValueError, ValidationError)):
			await extractor.extract(episode, [])


async def test_reconciliador_envia_candidatos_e_parecidos_e_devolve_decisoes():
	seen_prompts: list[str] = []

	def handler(request: httpx.Request) -> httpx.Response:
		payload = json.loads(request.content)
		seen_prompts.append(json.dumps(payload["messages"], ensure_ascii=False))
		return chat_response(
			json.dumps(
				{
					"decisions": [
						{
							"candidate_index": 0,
							"action": "supersede",
							"target_fact_id": "f1",
							"statement": "Bruno largou o LoL de vez.",
						}
					]
				}
			)
		)

	async with httpx.AsyncClient(transport=httpx.MockTransport(handler)) as http:
		reconciler = OpenRouterFactReconciler(
			base_url="https://openrouter.test/api/v1",
			model="z-ai/glm-5.3-flash",
			api_key="chave-or",
			http_async_client=http,
		)
		episode = Episode(channel_id="c1", messages=(msg(2, 60, "larguei o LoL de vez", "bruno"),))
		candidates = [ValidFactCandidate("id-bruno", "habito", "Bruno largou o LoL de vez.", "self", ("c1-m2",))]
		similar = {
			0: [
				Fact(
					id="f1",
					channel_id="c1",
					subject_id="id-bruno",
					kind="habito",
					statement="Bruno joga LoL todo dia.",
					source="self",
					evidence=("c1-m1",),
					episode_key="c1:1",
					observed_at=later(0),
				)
			]
		}
		decisions = await reconciler.reconcile(episode, candidates, similar)

	assert decisions == [
		ReconcileDecision(
			candidate_index=0,
			action="supersede",
			target_fact_id="f1",
			statement="Bruno largou o LoL de vez.",
		)
	]
	assert "f1" in seen_prompts[0]
	assert "Bruno joga LoL todo dia." in seen_prompts[0]


async def test_reconciliador_com_resposta_malformada_vira_erro():
	def handler(_request: httpx.Request) -> httpx.Response:
		return chat_response('{"decisions": [{"action": "invalida"}]}')

	async with httpx.AsyncClient(transport=httpx.MockTransport(handler)) as http:
		reconciler = OpenRouterFactReconciler(
			base_url="https://openrouter.test/api/v1",
			model="z-ai/glm-5.3-flash",
			api_key="chave-or",
			http_async_client=http,
		)
		episode = Episode(channel_id="c1", messages=(msg(2, 60, "oi", "bruno"),))
		candidates = [ValidFactCandidate("id-bruno", "gosto", "Bruno gosta de café.", "self", ("c1-m2",))]
		with pytest.raises((ValueError, ValidationError)):
			await reconciler.reconcile(episode, candidates, {0: []})


async def test_profile_writer_gera_cartao_via_lcel_marcando_other():
	seen_prompts: list[str] = []

	def handler(request: httpx.Request) -> httpx.Response:
		payload = json.loads(request.content)
		seen_prompts.append(json.dumps(payload["messages"], ensure_ascii=False))
		return chat_response("Largou Elden Ring no segundo chefe. Segundo outro membro, adora café.")

	async with httpx.AsyncClient(transport=httpx.MockTransport(handler)) as http:
		writer = OpenRouterProfileWriter(
			base_url="https://openrouter.test/api/v1",
			model="z-ai/glm-5.3-flash",
			api_key="chave-or",
			http_async_client=http,
		)
		facts = [
			Fact("f1", "c1", "id-bruno", "opiniao", "Bruno largou Elden Ring.", "self", ("c1-m1",), "c1:1", later(0)),
			Fact("f2", "c1", "id-bruno", "gosto", "Bruno adora café.", "other", ("c1-m2",), "c1:2", later(10)),
		]
		card = await writer.write(member_name="Bruno", facts=facts, max_chars=600)

	assert card == "Largou Elden Ring no segundo chefe. Segundo outro membro, adora café."
	assert "segundo outro membro" in seen_prompts[0]
	assert "Bruno largou Elden Ring." in seen_prompts[0]


async def test_extrator_aceita_fato_do_grupo_e_licao_e_o_prompt_ensina_a_separar():
	seen: list[str] = []

	def handler(request: httpx.Request) -> httpx.Response:
		seen.append(json.dumps(json.loads(request.content)["messages"], ensure_ascii=False))
		return chat_response(
			json.dumps(
				{
					"facts": [
						{
							"subject_id": "group:c1",
							"kind": "piada_interna",
							"statement": "Sextou é sagrado no grupo.",
							"source": "other",
							"evidence": ["c1-m1"],
						},
						{
							"subject_id": "bot",
							"kind": "licao",
							"statement": "Não chamar o Caio de Kaio.",
							"source": "other",
							"evidence": ["c1-m1"],
						},
					]
				}
			)
		)

	async with httpx.AsyncClient(transport=httpx.MockTransport(handler)) as http:
		extractor = OpenRouterFactExtractor(
			base_url="https://openrouter.test/api/v1", model="m", api_key="k", http_async_client=http
		)
		episode = Episode(channel_id="c1", messages=(msg(1, 0, "sextou é sagrado", "bruno"),))
		candidates = await extractor.extract(episode, [])

	assert [(c.subject_id, c.kind) for c in candidates] == [("group:c1", "piada_interna"), ("bot", "licao")]
	assert "group:c1" in seen[0]
	assert "licao" in seen[0]


async def test_escritor_do_cartao_do_grupo_nao_resume_licoes_e_respeita_o_teto():
	seen: list[str] = []

	def handler(request: httpx.Request) -> httpx.Response:
		seen.append(json.dumps(json.loads(request.content)["messages"], ensure_ascii=False))
		return chat_response("O grupo sagra a sexta.")

	async with httpx.AsyncClient(transport=httpx.MockTransport(handler)) as http:
		writer = OpenRouterProfileWriter(
			base_url="https://openrouter.test/api/v1", model="m", api_key="k", http_async_client=http
		)
		facts = [Fact("g1", "c1", "group:c1", "piada_interna", "Sextou é sagrado.", "other", (), "c1:1", later(0))]
		card = await writer.write_group(facts=facts, max_chars=900)

	assert card == "O grupo sagra a sexta."
	assert "Sextou é sagrado." in seen[0]
	assert "900" in seen[0]
	assert "piada_interna" in seen[0]
