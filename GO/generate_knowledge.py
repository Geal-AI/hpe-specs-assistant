#!/usr/bin/env python3
"""
LLM-Assisted Knowledge Base Generator

Uses LLM to generate high-quality canonical Q&A pairs from HPE spec documents.
This runs offline during build/training phase, not at query time.

Process:
1. Parse spec documents to extract structured data (processors, memory, etc.)
2. Use LLM to generate diverse question variations
3. Use LLM to generate high-quality verified answers
4. Store in learning.db for instant retrieval at query time

Usage:
    python generate_knowledge.py --specs DL345-G12-V2.md DL380-G12-V2.md --output learning.db
    python generate_knowledge.py --specs *.md --output learning.db --llm-endpoint http://localhost:11434
"""

import argparse
import json
import re
import sqlite3
import time
import requests
from pathlib import Path
from typing import Dict, List, Any, Optional, Tuple
from concurrent.futures import ThreadPoolExecutor, as_completed
import hashlib


# Default LLM settings - use a capable model for knowledge generation
DEFAULT_LLM_ENDPOINT = "http://localhost:11434/api/generate"
DEFAULT_LLM_MODEL = "llama3.1:70b"  # Use larger model for better quality
FALLBACK_LLM_MODEL = "llama3.1:8b"


class LLMClient:
    """Client for LLM interactions during knowledge generation."""

    def __init__(self, endpoint: str, model: str, timeout: int = 120):
        self.endpoint = endpoint
        self.model = model
        self.timeout = timeout
        self._check_model()

    def _check_model(self):
        """Check if model is available, fall back if not."""
        try:
            # Try to use the model
            resp = requests.post(
                self.endpoint,
                json={"model": self.model, "prompt": "test", "stream": False},
                timeout=30,
            )
            if resp.status_code != 200:
                print(
                    f"  Warning: {self.model} not available, using {FALLBACK_LLM_MODEL}"
                )
                self.model = FALLBACK_LLM_MODEL
        except Exception as e:
            print(f"  Warning: LLM check failed ({e}), using {FALLBACK_LLM_MODEL}")
            self.model = FALLBACK_LLM_MODEL

    def generate(
        self, prompt: str, system: Optional[str] = None, temperature: float = 0.3
    ) -> str:
        """Generate text from LLM."""
        payload = {
            "model": self.model,
            "prompt": prompt,
            "stream": False,
            "options": {"temperature": temperature},
        }
        if system:
            payload["system"] = system

        try:
            resp = requests.post(self.endpoint, json=payload, timeout=self.timeout)
            resp.raise_for_status()
            return resp.json().get("response", "").strip()
        except Exception as e:
            print(f"    LLM error: {e}")
            return ""

    def generate_json(
        self, prompt: str, system: Optional[str] = None
    ) -> Optional[Dict]:
        """Generate JSON from LLM with parsing."""
        response = self.generate(prompt, system, temperature=0.1)

        # Try to extract JSON from response
        try:
            # Find JSON in response
            json_match = re.search(r"\{[\s\S]*\}", response)
            if json_match:
                return json.loads(json_match.group())

            # Try array
            json_match = re.search(r"\[[\s\S]*\]", response)
            if json_match:
                return json.loads(json_match.group())
        except json.JSONDecodeError:
            pass

        return None


def init_database(db_path: str) -> sqlite3.Connection:
    """Initialize the learning database with schema."""
    conn = sqlite3.connect(db_path)

    # Read and execute schema
    schema_path = Path(__file__).parent / "internal/learning/schema.sql"
    if schema_path.exists():
        with open(schema_path) as f:
            conn.executescript(f.read())
    else:
        # Inline schema if file not found
        conn.executescript(SCHEMA_SQL)

    return conn


def parse_markdown_tables(content: str) -> List[Dict[str, Any]]:
    """Extract tables from markdown content."""
    tables = []
    lines = content.split("\n")
    current_section = "Unknown"

    i = 0
    while i < len(lines):
        line = lines[i].strip()

        # Track section headers
        if line.startswith("#"):
            current_section = line.lstrip("#").strip()

        # Look for table header (line with |)
        if "|" in line and not line.startswith("#"):
            headers = [h.strip() for h in line.split("|") if h.strip()]

            # Check for separator line
            if i + 1 < len(lines) and re.match(r"^[\s|:-]+$", lines[i + 1]):
                i += 2  # Skip header and separator

                rows = []
                while (
                    i < len(lines)
                    and "|" in lines[i]
                    and not lines[i].strip().startswith("#")
                ):
                    row_data = [
                        cell.strip() for cell in lines[i].split("|") if cell.strip()
                    ]
                    if len(row_data) >= len(headers):
                        row = dict(zip(headers, row_data[: len(headers)]))
                        rows.append(row)
                    i += 1

                if rows:
                    tables.append(
                        {"section": current_section, "headers": headers, "rows": rows}
                    )
                continue

        i += 1

    return tables


def extract_model_name(filename: str) -> str:
    """Extract model name from filename like DL345-G12-V2.md."""
    match = re.search(r"(DL\d{3})-G(\d+)", filename)
    if match:
        return f"{match.group(1)} Gen{match.group(2)}"
    return filename.replace(".md", "")


def extract_processors(tables: List[Dict], model_name: str) -> List[Dict]:
    """Extract processor information from tables."""
    processors = []

    for table in tables:
        headers_lower = [h.lower() for h in table["headers"]]

        # Look for processor tables
        has_sku = any(h in headers_lower for h in ["sku#", "part number", "sku"])
        has_proc = any(
            h in headers_lower
            for h in [
                "processor",
                "processors",
                "cpu",
                "cores",
                "frequency",
                "cpu cores",
            ]
        )

        if has_sku and has_proc:
            for row in table["rows"]:
                # Find SKU column
                sku = None
                for h in ["SKU#", "Part Number", "SKU", "sku#", "part number"]:
                    if h in row:
                        sku = row[h]
                        break

                if not sku or not re.match(r"P\d{5}-B21", sku):
                    continue

                # Determine brand from row content
                row_str = " ".join(str(v) for v in row.values()).lower()
                if "epyc" in row_str or "amd" in row_str or "turin" in row_str:
                    brand = "AMD"
                    family = "EPYC"
                elif (
                    "xeon" in row_str
                    or "intel" in row_str
                    or "granite" in row_str
                    or "sierra" in row_str
                ):
                    brand = "Intel"
                    family = "Xeon"
                else:
                    continue

                # Extract cores
                cores = None
                for h in ["Cores", "CPU Cores", "cores"]:
                    if h in row:
                        match = re.search(r"(\d+)", str(row[h]))
                        if match:
                            cores = int(match.group(1))
                            break

                # Try to get cores from description
                if not cores:
                    for v in row.values():
                        match = re.search(r"(\d+)C[,\s]", str(v))
                        if match:
                            cores = int(match.group(1))
                            break

                # Extract model number
                proc_model = None
                for h in ["Model", "CPU Name", "Processor Description", "Processors"]:
                    if h in row:
                        # Extract model like "9965", "6780E", "9655P"
                        matches = re.findall(r"\b(\d{4}[A-Z]?)\b", str(row[h]))
                        if matches:
                            proc_model = matches[
                                -1
                            ]  # Take last match (usually the model)
                            break

                # Extract TDP
                tdp = None
                for h in ["Wattage", "TDP", "wattage"]:
                    if h in row:
                        match = re.search(r"(\d+)\s*W?", str(row[h]))
                        if match:
                            tdp = int(match.group(1))
                            break

                # Extract generation/codename
                generation = None
                for h in ["Codename", "CPU Arch", "Generation"]:
                    if h in row:
                        val = str(row[h])
                        if "Turin" in val:
                            generation = "Turin"
                        elif "Granite" in val:
                            generation = "Granite Rapids"
                        elif "Sierra" in val:
                            generation = "Sierra Forest"

                # Extract frequency
                freq = None
                for h in ["Frequency", "Frequency (GHz)", "frequency"]:
                    if h in row:
                        match = re.search(r"([\d.]+)", str(row[h]))
                        if match:
                            freq = float(match.group(1))
                            break

                processors.append(
                    {
                        "sku": sku,
                        "model_name": proc_model or sku,
                        "brand": brand,
                        "family": family,
                        "cores": cores,
                        "frequency_ghz": freq,
                        "tdp_watts": tdp,
                        "generation": generation,
                        "server_model": model_name,
                    }
                )

    return processors


def extract_memory(tables: List[Dict]) -> List[Dict]:
    """Extract memory information from tables."""
    memory = []

    for table in tables:
        headers_lower = [h.lower() for h in table["headers"]]

        # Look for memory tables
        has_sku = any(h in headers_lower for h in ["sku#", "part number", "sku"])
        has_mem = any(
            "memory" in h or "dimm" in h or "rdimm" in h for h in headers_lower
        )

        if has_sku and (has_mem or "memory" in table.get("section", "").lower()):
            for row in table["rows"]:
                # Find SKU
                sku = None
                for h in ["SKU#", "Part Number", "SKU"]:
                    if h in row:
                        sku = row[h]
                        break

                if not sku or not re.match(r"P\d{5}-B21", sku):
                    continue

                # Extract capacity
                capacity_gb = None
                row_str = " ".join(str(v) for v in row.values())
                match = re.search(r"(\d+)\s*GB", row_str)
                if match:
                    capacity_gb = int(match.group(1))

                if not capacity_gb:
                    continue

                # Extract speed
                speed = None
                match = re.search(r"(\d{4})\s*MT/s", row_str)
                if match:
                    speed = int(match.group(1))

                # Determine type
                mem_type = "RDIMM"
                if "LRDIMM" in row_str:
                    mem_type = "LRDIMM"
                elif "3DS" in row_str:
                    mem_type = "3DS RDIMM"

                # Extract ranks
                ranks = None
                if "Quad Rank" in row_str:
                    ranks = 4
                elif "Dual Rank" in row_str:
                    ranks = 2
                elif "Single Rank" in row_str:
                    ranks = 1

                memory.append(
                    {
                        "sku": sku,
                        "capacity_gb": capacity_gb,
                        "type": mem_type,
                        "speed_mts": speed,
                        "ranks": ranks,
                    }
                )

    return memory


def extract_storage(tables: List[Dict]) -> List[Dict]:
    """Extract storage options from tables."""
    storage = []

    for table in tables:
        section_lower = table.get("section", "").lower()
        headers_lower = [h.lower() for h in table["headers"]]

        # Look for storage tables
        has_sku = any(h in headers_lower for h in ["sku#", "part number", "sku"])
        is_storage = (
            "storage" in section_lower
            or "drive" in section_lower
            or "disk" in section_lower
        )

        if has_sku and is_storage:
            for row in table["rows"]:
                sku = None
                for h in ["SKU#", "Part Number", "SKU"]:
                    if h in row:
                        sku = row[h]
                        break

                if not sku or not re.match(r"P\d{5}-B21", sku):
                    continue

                row_str = " ".join(str(v) for v in row.values())

                # Extract capacity
                capacity = None
                capacity_unit = None
                match = re.search(r"([\d.]+)\s*(TB|GB)", row_str)
                if match:
                    capacity = float(match.group(1))
                    capacity_unit = match.group(2)

                # Determine type
                drive_type = None
                if "NVMe" in row_str:
                    drive_type = "NVMe"
                elif "SAS" in row_str:
                    drive_type = "SAS"
                elif "SATA" in row_str:
                    drive_type = "SATA"

                # Form factor
                form_factor = None
                if "EDSFF" in row_str or "E3.S" in row_str:
                    form_factor = "EDSFF"
                elif "SFF" in row_str or "2.5" in row_str:
                    form_factor = "SFF"
                elif "LFF" in row_str or "3.5" in row_str:
                    form_factor = "LFF"

                if capacity:
                    storage.append(
                        {
                            "sku": sku,
                            "capacity": capacity,
                            "capacity_unit": capacity_unit,
                            "type": drive_type,
                            "form_factor": form_factor,
                        }
                    )

    return storage


def generate_model_facts(model_name: str, content: str, processors: List[Dict]) -> Dict:
    """Generate model facts from content analysis."""
    content_lower = content.lower()

    # Determine processor brand from extracted processors
    if processors:
        brand = processors[0]["brand"]
        family = processors[0]["family"]
        generation = processors[0].get("generation")
    elif "epyc" in content_lower or "amd" in content_lower:
        brand = "AMD"
        family = "EPYC"
        generation = "Turin"
    else:
        brand = "Intel"
        family = "Xeon"
        generation = "Granite Rapids"

    # Determine max processors - hardcoded knowledge
    if "DL345" in model_name:
        max_procs = 1
        form_factor = "2U"
    elif "DL380" in model_name:
        max_procs = 2
        form_factor = "2U"
    elif "DL360" in model_name:
        max_procs = 2
        form_factor = "1U"
    else:
        max_procs = 2 if "2p" in content_lower or "dual socket" in content_lower else 1
        form_factor = "1U" if "1u" in content_lower else "2U"

    # Extract max memory
    max_memory = None
    match = re.search(
        r"(?:max(?:imum)?|up to)\s*([\d.]+)\s*TB\s*(?:of\s*)?(?:memory|ram)",
        content_lower,
    )
    if match:
        max_memory = float(match.group(1))

    return {
        "model_name": model_name,
        "processor_brand": brand,
        "processor_family": family,
        "processor_generation": generation,
        "max_processors": max_procs,
        "memory_type": "DDR5",
        "max_memory_tb": max_memory,
        "management_controller": "iLO7",
        "form_factor": form_factor,
        "pcie_generation": 5,
    }


def generate_canonical_qa_with_llm(
    llm: LLMClient,
    model_name: str,
    facts: Dict,
    processors: List[Dict],
    memory: List[Dict],
    storage: List[Dict],
    content: str,
) -> List[Dict]:
    """Use LLM to generate diverse, high-quality canonical Q&A pairs."""
    qa_pairs = []

    # === PHASE 1: Generate base canonical answers (verified facts) ===

    # These are 100% accurate based on extracted data
    base_qa = generate_base_canonical_qa(model_name, facts, processors, memory, storage)
    qa_pairs.extend(base_qa)

    # === PHASE 2: Use LLM to generate question variations ===

    print(f"    Generating question variations with LLM...")

    system_prompt = """You are helping generate training data for an HPE server assistant.
Generate natural variations of questions that users might ask. Include:
- Formal and informal phrasings
- Questions with typos or grammar issues
- Shorthand/abbreviated versions
- Non-native English patterns

Output JSON array of question strings only."""

    for qa in base_qa[:20]:  # Limit to avoid too many LLM calls
        variation_prompt = f"""Generate 5 natural variations of this question:
Original: "{qa["question_normalized"]}"

The answer is about: {qa["answer_text"][:100]}...

Return JSON array of strings like: ["variation 1", "variation 2", ...]"""

        variations = llm.generate_json(variation_prompt, system_prompt)
        if variations and isinstance(variations, list):
            for var in variations:
                if isinstance(var, str) and var.strip():
                    qa_pairs.append(
                        {
                            "question_normalized": var.lower().strip(),
                            "question_pattern": None,
                            "category": qa["category"],
                            "model_scope": qa.get("model_scope"),
                            "answer_text": qa["answer_text"],
                            "answer_source": "llm_variation",
                            "canonical_parent": qa["question_normalized"],
                        }
                    )

    # === PHASE 3: Use LLM to generate complex Q&A from documentation ===

    print(f"    Generating complex Q&A from documentation...")

    # Extract key sections for complex questions
    sections_for_qa = extract_key_sections(content)

    qa_generation_prompt = """Based on this HPE server documentation section, generate 3 specific Q&A pairs.
Focus on technical details that users would actually ask about.

Documentation:
{section}

Generate JSON with this format:
{{
  "qa_pairs": [
    {{"question": "...", "answer": "...", "category": "processor|memory|storage|networking|power|cooling|configuration"}}
  ]
}}

Make answers detailed and accurate. Include specific numbers, SKUs, or specifications when available."""

    for section_name, section_content in sections_for_qa[:10]:  # Limit sections
        if len(section_content) < 100:
            continue

        prompt = qa_generation_prompt.format(section=section_content[:2000])
        result = llm.generate_json(prompt)

        if result and "qa_pairs" in result:
            for qa in result["qa_pairs"]:
                if qa.get("question") and qa.get("answer"):
                    qa_pairs.append(
                        {
                            "question_normalized": qa["question"].lower().strip(),
                            "question_pattern": None,
                            "category": qa.get("category", "general"),
                            "model_scope": model_name,
                            "answer_text": qa["answer"],
                            "answer_source": "llm_generated",
                            "confidence": 0.9,  # Slightly lower since LLM generated
                        }
                    )

    return qa_pairs


def generate_base_canonical_qa(
    model_name: str,
    facts: Dict,
    processors: List[Dict],
    memory: List[Dict],
    storage: List[Dict],
) -> List[Dict]:
    """Generate verified canonical Q&A from extracted facts."""
    qa_pairs = []
    model_lower = model_name.lower().replace(" ", "")

    # === PROCESSOR QUESTIONS ===

    # What processor type
    qa_pairs.append(
        {
            "question_normalized": f"what processor does {model_lower} use",
            "category": "processor",
            "model_scope": model_name,
            "answer_text": f"The {model_name} uses **{facts['processor_brand']} {facts['processor_family']}** processors ({facts.get('processor_generation', 'current generation')}).",
            "answer_source": "verified_fact",
        }
    )

    # Alternate phrasings
    for q in [
        f"what cpu does {model_lower} have",
        f"which processor is in {model_lower}",
        f"{model_lower} processor type",
    ]:
        qa_pairs.append(
            {
                "question_normalized": q,
                "category": "processor",
                "model_scope": model_name,
                "answer_text": f"The {model_name} uses **{facts['processor_brand']} {facts['processor_family']}** processors ({facts.get('processor_generation', 'current generation')}).",
                "answer_source": "verified_fact",
            }
        )

    # Processor count
    if facts["max_processors"] == 1:
        proc_answer = f"The {model_name} is a **single-socket (1P)** server. It supports only 1 processor."
    else:
        proc_answer = f"The {model_name} is a **dual-socket (2P)** server. It supports up to {facts['max_processors']} processors."

    for q in [
        f"how many processors does {model_lower} support",
        f"max processors in {model_lower}",
        f"is {model_lower} single or dual socket",
        f"{model_lower} socket count",
    ]:
        qa_pairs.append(
            {
                "question_normalized": q,
                "category": "processor",
                "model_scope": model_name,
                "answer_text": proc_answer,
                "answer_source": "verified_fact",
            }
        )

    # Can support 2 processors?
    if facts["max_processors"] == 1:
        dual_answer = f"**No**, the {model_name} is a single-socket (1P) server. It only supports 1 processor."
    else:
        dual_answer = f"**Yes**, the {model_name} is a dual-socket (2P) server. It supports up to 2 processors."

    for q in [
        f"can {model_lower} support 2 processors",
        f"does {model_lower} support dual processors",
        f"can i put 2 cpus in {model_lower}",
    ]:
        qa_pairs.append(
            {
                "question_normalized": q,
                "category": "processor",
                "model_scope": model_name,
                "answer_text": dual_answer,
                "answer_source": "verified_fact",
            }
        )

    # Wrong processor type questions (mismatch detection)
    wrong_brand = "Intel Xeon" if facts["processor_brand"] == "AMD" else "AMD EPYC"
    correct_brand = f"{facts['processor_brand']} {facts['processor_family']}"

    wrong_brand_lower = wrong_brand.lower().replace(" ", "")
    qa_pairs.append(
        {
            "question_normalized": f"how many {wrong_brand_lower} processors does {model_lower} support",
            "category": "processor",
            "model_scope": model_name,
            "answer_text": f"The {model_name} does **not** use {wrong_brand} processors. It uses **{correct_brand}** processors. "
            + (
                "The DL380 Gen12 uses Intel Xeon processors."
                if facts["processor_brand"] == "AMD"
                else "The DL345 Gen12 uses AMD EPYC processors."
            ),
            "answer_source": "mismatch_correction",
        }
    )

    # === MEMORY QUESTIONS ===

    qa_pairs.append(
        {
            "question_normalized": f"what memory type does {model_lower} use",
            "category": "memory",
            "model_scope": model_name,
            "answer_text": f"The {model_name} uses **{facts['memory_type']}** memory (DDR5 RDIMMs). DDR4 is not compatible with Gen12 servers.",
            "answer_source": "verified_fact",
        }
    )

    # DDR4 mismatch
    for q in [
        f"can i use ddr4 in {model_lower}",
        f"does {model_lower} support ddr4",
        f"put ddr4 memory in {model_lower}",
    ]:
        qa_pairs.append(
            {
                "question_normalized": q,
                "category": "memory",
                "model_scope": model_name,
                "answer_text": f"**No**, the {model_name} only supports **DDR5** memory. DDR4 memory is not compatible with Gen12 servers.",
                "answer_source": "mismatch_correction",
            }
        )

    # Max memory
    if facts.get("max_memory_tb"):
        qa_pairs.append(
            {
                "question_normalized": f"what is the maximum memory for {model_lower}",
                "category": "memory",
                "model_scope": model_name,
                "answer_text": f"The {model_name} supports up to **{facts['max_memory_tb']} TB** of DDR5 memory.",
                "answer_source": "verified_fact",
            }
        )

    # === MANAGEMENT QUESTIONS ===

    for q in [
        f"what ilo version does {model_lower} have",
        f"what management controller is on {model_lower}",
        f"{model_lower} ilo version",
    ]:
        qa_pairs.append(
            {
                "question_normalized": q,
                "category": "management",
                "model_scope": model_name,
                "answer_text": f"The {model_name} uses **{facts['management_controller']}** (Integrated Lights-Out 7).",
                "answer_source": "verified_fact",
            }
        )

    # iLO6 mismatch
    for q in [
        f"what ilo6 features are available on {model_lower}",
        f"does {model_lower} have ilo6",
        f"{model_lower} ilo6",
    ]:
        qa_pairs.append(
            {
                "question_normalized": q,
                "category": "management",
                "model_scope": model_name,
                "answer_text": f"The {model_name} does **not** use iLO6. Gen12 servers use **iLO7**, which is the newer version with enhanced security and management features. iLO6 was used in Gen10/Gen11 servers.",
                "answer_source": "mismatch_correction",
            }
        )

    # === FORM FACTOR ===

    for q in [
        f"what form factor is {model_lower}",
        f"is {model_lower} 1u or 2u",
        f"{model_lower} rack size",
    ]:
        qa_pairs.append(
            {
                "question_normalized": q,
                "category": "chassis",
                "model_scope": model_name,
                "answer_text": f"The {model_name} is a **{facts['form_factor']}** rack server.",
                "answer_source": "verified_fact",
            }
        )

    # === PCIe ===

    qa_pairs.append(
        {
            "question_normalized": f"what pcie generation does {model_lower} support",
            "category": "riser",
            "model_scope": model_name,
            "answer_text": f"The {model_name} supports **PCIe Gen{facts['pcie_generation']}**. It is backward compatible with PCIe Gen4 and Gen3 cards.",
            "answer_source": "verified_fact",
        }
    )

    # === PROCESSOR SKU LOOKUPS ===

    for proc in processors:
        if proc.get("model_name") and proc.get("sku"):
            model_num = proc["model_name"]

            # Build detailed answer
            answer_parts = [
                f"The SKU for the {proc['brand']} {proc['family']} {model_num} processor is **{proc['sku']}**."
            ]
            if proc.get("cores"):
                answer_parts.append(f"It has {proc['cores']} cores")
            if proc.get("frequency_ghz"):
                answer_parts.append(f"base frequency of {proc['frequency_ghz']} GHz")
            if proc.get("tdp_watts"):
                answer_parts.append(f"TDP of {proc['tdp_watts']}W")

            answer = answer_parts[0]
            if len(answer_parts) > 1:
                answer += " " + ", ".join(answer_parts[1:]) + "."

            # Multiple question formats
            for q in [
                f"what is the sku for {proc['family'].lower()} {model_num}",
                f"sku for {model_num}",
                f"part number for {model_num}",
                f"{model_num} sku",
                f"pn for {model_num}",
            ]:
                qa_pairs.append(
                    {
                        "question_normalized": q.lower(),
                        "category": "processor",
                        "model_scope": model_name,
                        "answer_text": answer,
                        "answer_source": "verified_fact",
                    }
                )

    # === MEMORY SKU LOOKUPS ===

    for mem in memory:
        answer = (
            f"The SKU for the {mem['capacity_gb']}GB {mem['type']} is **{mem['sku']}**."
        )
        if mem.get("speed_mts"):
            answer += f" Speed: {mem['speed_mts']} MT/s."
        if mem.get("ranks"):
            rank_name = {1: "Single", 2: "Dual", 4: "Quad"}.get(
                mem["ranks"], str(mem["ranks"])
            )
            answer += f" {rank_name} Rank."

        for q in [
            f"sku for {mem['capacity_gb']}gb memory",
            f"part number for {mem['capacity_gb']}gb dimm",
            f"{mem['capacity_gb']}gb memory sku",
        ]:
            qa_pairs.append(
                {
                    "question_normalized": q.lower(),
                    "category": "memory",
                    "model_scope": None,  # Memory is cross-model
                    "answer_text": answer,
                    "answer_source": "verified_fact",
                }
            )

    return qa_pairs


def extract_key_sections(content: str) -> List[Tuple[str, str]]:
    """Extract key sections from markdown for Q&A generation."""
    sections = []
    current_section = ""
    current_content = []

    for line in content.split("\n"):
        if line.startswith("##"):
            if current_section and current_content:
                sections.append((current_section, "\n".join(current_content)))
            current_section = line.lstrip("#").strip()
            current_content = []
        else:
            current_content.append(line)

    if current_section and current_content:
        sections.append((current_section, "\n".join(current_content)))

    return sections


def generate_mismatch_rules(model_facts: List[Dict]) -> List[Dict]:
    """Generate mismatch detection rules."""
    rules = []

    # Find AMD and Intel models
    amd_models = [f["model_name"] for f in model_facts if f["processor_brand"] == "AMD"]
    intel_models = [
        f["model_name"] for f in model_facts if f["processor_brand"] == "Intel"
    ]

    # Intel on AMD model
    for model in amd_models:
        model_pattern = model.lower().replace(" ", r"\s*")
        rules.append(
            {
                "rule_name": f"{model.replace(' ', '_')}_intel_mismatch",
                "description": f"Detect Intel processor questions for AMD-based {model}",
                "trigger_pattern": rf"(?:intel|xeon).*{model_pattern}|{model_pattern}.*(?:intel|xeon)",
                "applies_to_model": model,
                "correction_type": "wrong_processor",
                "correction_message": f"The {model} uses **AMD EPYC** processors, not Intel Xeon. Intel Xeon processors are used in DL380 Gen12.",
                "priority": 100,
            }
        )

    # AMD on Intel model
    for model in intel_models:
        model_pattern = model.lower().replace(" ", r"\s*")
        rules.append(
            {
                "rule_name": f"{model.replace(' ', '_')}_amd_mismatch",
                "description": f"Detect AMD processor questions for Intel-based {model}",
                "trigger_pattern": rf"(?:amd|epyc).*{model_pattern}|{model_pattern}.*(?:amd|epyc)",
                "applies_to_model": model,
                "correction_type": "wrong_processor",
                "correction_message": f"The {model} uses **Intel Xeon** processors, not AMD EPYC. AMD EPYC processors are used in DL345 Gen12.",
                "priority": 100,
            }
        )

    # DDR4 on Gen12
    rules.append(
        {
            "rule_name": "gen12_ddr4_mismatch",
            "description": "Detect DDR4 memory questions for Gen12 servers",
            "trigger_pattern": r"ddr4.*gen\s*12|gen\s*12.*ddr4|ddr4.*dl[3-4]\d{2}|dl[3-4]\d{2}.*ddr4",
            "applies_to_model": None,
            "correction_type": "wrong_memory",
            "correction_message": "Gen12 servers use **DDR5 memory only**. DDR4 is not compatible with Gen12 servers.",
            "priority": 90,
        }
    )

    # iLO6 on Gen12
    rules.append(
        {
            "rule_name": "gen12_ilo6_mismatch",
            "description": "Detect iLO6 questions for Gen12 servers",
            "trigger_pattern": r"ilo\s*6.*(?:gen\s*12|dl[3-4]\d{2})|(?:gen\s*12|dl[3-4]\d{2}).*ilo\s*6",
            "applies_to_model": None,
            "correction_type": "wrong_version",
            "correction_message": "Gen12 servers use **iLO7**, not iLO6. iLO6 is used in Gen10/Gen11 servers.",
            "priority": 90,
        }
    )

    # Models not covered
    for model in ["DL360", "DL385", "ML350", "DL325", "DL365"]:
        rules.append(
            {
                "rule_name": f"{model.lower()}_not_covered",
                "description": f"{model} is asked about but not in our docs",
                "trigger_pattern": rf"{model.lower()}",
                "applies_to_model": None,
                "correction_type": "not_covered",
                "correction_message": f"I don't have documentation for the {model}. I can help with **DL345 Gen12** and **DL380 Gen12** servers.",
                "priority": 80,
            }
        )

    return rules


def populate_database(
    conn: sqlite3.Connection,
    model_facts: List[Dict],
    processors: List[Dict],
    memory: List[Dict],
    qa_pairs: List[Dict],
    mismatch_rules: List[Dict],
):
    """Populate the database with extracted knowledge."""
    cursor = conn.cursor()

    # Insert model facts
    for fact in model_facts:
        cursor.execute(
            """
            INSERT OR REPLACE INTO model_facts 
            (model_name, processor_brand, processor_family, processor_generation,
             max_processors, memory_type, max_memory_tb, management_controller, 
             form_factor, pcie_generation)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
        """,
            (
                fact["model_name"],
                fact["processor_brand"],
                fact["processor_family"],
                fact.get("processor_generation"),
                fact["max_processors"],
                fact["memory_type"],
                fact.get("max_memory_tb"),
                fact["management_controller"],
                fact.get("form_factor"),
                fact.get("pcie_generation"),
            ),
        )

    # Insert known processors
    for proc in processors:
        cursor.execute(
            """
            INSERT OR REPLACE INTO known_processors
            (sku, model_name, brand, family, cores, tdp_watts, generation, supported_models)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?)
        """,
            (
                proc["sku"],
                proc["model_name"],
                proc["brand"],
                proc["family"],
                proc.get("cores"),
                proc.get("tdp_watts"),
                proc.get("generation"),
                json.dumps([proc.get("server_model", "")]),
            ),
        )

    # Insert known memory
    for mem in memory:
        cursor.execute(
            """
            INSERT OR REPLACE INTO known_memory
            (sku, capacity_gb, type, speed_mts, ranks)
            VALUES (?, ?, ?, ?, ?)
        """,
            (
                mem["sku"],
                mem["capacity_gb"],
                mem["type"],
                mem.get("speed_mts"),
                mem.get("ranks"),
            ),
        )

    # Insert canonical Q&A
    for qa in qa_pairs:
        cursor.execute(
            """
            INSERT OR REPLACE INTO canonical_questions
            (question_normalized, question_pattern, category, model_scope, 
             answer_text, answer_source, confidence)
            VALUES (?, ?, ?, ?, ?, ?, ?)
        """,
            (
                qa["question_normalized"],
                qa.get("question_pattern"),
                qa["category"],
                qa.get("model_scope"),
                qa["answer_text"],
                qa.get("answer_source", "generated"),
                qa.get("confidence", 1.0),
            ),
        )

    # Insert mismatch rules
    for rule in mismatch_rules:
        cursor.execute(
            """
            INSERT OR REPLACE INTO mismatch_rules
            (rule_name, description, trigger_pattern, applies_to_model, 
             correction_type, correction_message, priority)
            VALUES (?, ?, ?, ?, ?, ?, ?)
        """,
            (
                rule["rule_name"],
                rule.get("description"),
                rule["trigger_pattern"],
                rule.get("applies_to_model"),
                rule["correction_type"],
                rule["correction_message"],
                rule.get("priority", 100),
            ),
        )

    conn.commit()

    # Print summary
    print("\nDatabase populated:")
    cursor.execute("SELECT COUNT(*) FROM model_facts")
    print(f"  Model facts: {cursor.fetchone()[0]}")

    cursor.execute("SELECT COUNT(*) FROM known_processors")
    print(f"  Known processors: {cursor.fetchone()[0]}")

    cursor.execute("SELECT COUNT(*) FROM known_memory")
    print(f"  Known memory: {cursor.fetchone()[0]}")

    cursor.execute("SELECT COUNT(*) FROM canonical_questions")
    print(f"  Canonical Q&A pairs: {cursor.fetchone()[0]}")

    cursor.execute("SELECT COUNT(*) FROM mismatch_rules")
    print(f"  Mismatch rules: {cursor.fetchone()[0]}")


# Inline schema for standalone usage
SCHEMA_SQL = """
CREATE TABLE IF NOT EXISTS model_facts (
    model_name TEXT PRIMARY KEY,
    processor_brand TEXT NOT NULL,
    processor_family TEXT NOT NULL,
    processor_generation TEXT,
    max_processors INTEGER NOT NULL,
    memory_type TEXT NOT NULL,
    max_memory_tb REAL,
    management_controller TEXT NOT NULL,
    form_factor TEXT,
    pcie_generation INTEGER,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS known_processors (
    sku TEXT PRIMARY KEY,
    model_name TEXT NOT NULL,
    brand TEXT NOT NULL,
    family TEXT NOT NULL,
    cores INTEGER,
    threads INTEGER,
    base_freq_ghz REAL,
    turbo_freq_ghz REAL,
    tdp_watts INTEGER,
    generation TEXT,
    supported_models TEXT,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS known_memory (
    sku TEXT PRIMARY KEY,
    capacity_gb INTEGER NOT NULL,
    type TEXT NOT NULL,
    speed_mts INTEGER,
    ranks INTEGER,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS canonical_questions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    question_normalized TEXT NOT NULL,
    question_pattern TEXT,
    category TEXT NOT NULL,
    model_scope TEXT,
    answer_text TEXT NOT NULL,
    answer_source TEXT,
    confidence REAL DEFAULT 1.0,
    hit_count INTEGER DEFAULT 0,
    last_hit_at TIMESTAMP,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(question_normalized, model_scope)
);

CREATE TABLE IF NOT EXISTS question_variants (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    canonical_id INTEGER NOT NULL,
    variant_text TEXT NOT NULL,
    variant_normalized TEXT NOT NULL,
    similarity_score REAL,
    hit_count INTEGER DEFAULT 0,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (canonical_id) REFERENCES canonical_questions(id),
    UNIQUE(variant_normalized)
);

CREATE TABLE IF NOT EXISTS mismatch_rules (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    rule_name TEXT NOT NULL UNIQUE,
    description TEXT,
    trigger_pattern TEXT NOT NULL,
    applies_to_model TEXT,
    correction_type TEXT NOT NULL,
    correction_message TEXT NOT NULL,
    priority INTEGER DEFAULT 100,
    enabled BOOLEAN DEFAULT 1,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS learned_interactions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT,
    question_original TEXT NOT NULL,
    question_normalized TEXT NOT NULL,
    detected_model TEXT,
    detected_category TEXT,
    detected_intent TEXT,
    answer_source TEXT,
    answer_text TEXT,
    response_time_ms INTEGER,
    llm_tokens_used INTEGER,
    user_rating INTEGER,
    was_helpful BOOLEAN,
    promoted_to_canonical BOOLEAN DEFAULT 0,
    canonical_id INTEGER,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (canonical_id) REFERENCES canonical_questions(id)
);

CREATE INDEX IF NOT EXISTS idx_canonical_normalized ON canonical_questions(question_normalized);
CREATE INDEX IF NOT EXISTS idx_canonical_category ON canonical_questions(category);
CREATE INDEX IF NOT EXISTS idx_variants_normalized ON question_variants(variant_normalized);
CREATE INDEX IF NOT EXISTS idx_learned_normalized ON learned_interactions(question_normalized);
"""


def main():
    parser = argparse.ArgumentParser(
        description="Generate knowledge base from HPE specs"
    )
    parser.add_argument("--specs", nargs="+", required=True, help="Spec markdown files")
    parser.add_argument("--output", default="learning.db", help="Output database path")
    parser.add_argument(
        "--llm-endpoint",
        default=DEFAULT_LLM_ENDPOINT,
        help="LLM endpoint for generation",
    )
    parser.add_argument(
        "--llm-model", default=DEFAULT_LLM_MODEL, help="LLM model to use"
    )
    parser.add_argument(
        "--no-llm", action="store_true", help="Skip LLM-assisted generation"
    )

    args = parser.parse_args()

    print(f"Generating knowledge base: {args.output}")
    print("=" * 60)

    # Initialize LLM client
    llm = None
    if not args.no_llm:
        print(f"\nInitializing LLM ({args.llm_model})...")
        llm = LLMClient(args.llm_endpoint, args.llm_model)
        print(f"  Using model: {llm.model}")

    # Initialize database
    conn = init_database(args.output)

    all_model_facts = []
    all_processors = []
    all_memory = []
    all_storage = []
    all_qa_pairs = []

    for spec_file in args.specs:
        print(f"\nProcessing: {spec_file}")

        with open(spec_file) as f:
            content = f.read()

        model_name = extract_model_name(spec_file)
        print(f"  Model: {model_name}")

        # Parse tables
        tables = parse_markdown_tables(content)
        print(f"  Found {len(tables)} tables")

        # Extract components
        processors = extract_processors(tables, model_name)
        print(f"  Extracted {len(processors)} processors")

        memory = extract_memory(tables)
        print(f"  Extracted {len(memory)} memory options")

        storage = extract_storage(tables)
        print(f"  Extracted {len(storage)} storage options")

        # Generate model facts
        facts = generate_model_facts(model_name, content, processors)
        all_model_facts.append(facts)
        print(
            f"  Model: {facts['processor_brand']} {facts['processor_family']}, {facts['max_processors']}P, {facts['form_factor']}"
        )

        # Generate canonical Q&A
        if llm:
            qa_pairs = generate_canonical_qa_with_llm(
                llm, model_name, facts, processors, memory, storage, content
            )
        else:
            qa_pairs = generate_base_canonical_qa(
                model_name, facts, processors, memory, storage
            )
        print(f"  Generated {len(qa_pairs)} Q&A pairs")

        all_processors.extend(processors)
        all_memory.extend(memory)
        all_storage.extend(storage)
        all_qa_pairs.extend(qa_pairs)

    # Generate mismatch rules
    print("\nGenerating mismatch rules...")
    mismatch_rules = generate_mismatch_rules(all_model_facts)
    print(f"  Generated {len(mismatch_rules)} mismatch rules")

    # Populate database
    print("\nPopulating database...")
    populate_database(
        conn, all_model_facts, all_processors, all_memory, all_qa_pairs, mismatch_rules
    )

    conn.close()
    print(f"\n{'=' * 60}")
    print(f"Knowledge base generated: {args.output}")
    print(f"Total Q&A pairs: {len(all_qa_pairs)}")


if __name__ == "__main__":
    main()
