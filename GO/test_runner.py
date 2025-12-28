#!/usr/bin/env python3
"""
HPE Specs Assistant Test Runner

Runs test questions against the HPE Specs server, captures responses,
scores them using LLM validation, and stores results in SQLite.

Usage:
    python test_runner.py                    # Run all tests
    python test_runner.py --category general # Run specific category
    python test_runner.py --limit 10         # Run first N tests
    python test_runner.py --batch-id my_run  # Custom batch ID
    python test_runner.py --report           # Generate report from last run
"""

import argparse
import json
import re
import sqlite3
import time
import uuid
import requests
from datetime import datetime
from concurrent.futures import ThreadPoolExecutor, as_completed
from typing import Optional, Dict, Any, List, Tuple
import threading

# Configuration
DB_PATH = "/home/hstadmin/geal/test_questions.db"
HPE_SPECS_URL = "http://localhost:8088/v1/chat/completions"
OLLAMA_URL = "http://localhost:11440/api/generate"  # For scoring
SCORING_MODEL = "llama3.1:8b"
MAX_CONCURRENT = 4  # Concurrent test requests
TIMEOUT = 120  # Request timeout in seconds

# Thread-safe counter for progress
progress_lock = threading.Lock()
completed_count = 0
total_count = 0


def init_results_schema(conn: sqlite3.Connection):
    """Initialize the test results tables."""
    cursor = conn.cursor()

    # Test runs table - one row per batch
    cursor.execute("""
        CREATE TABLE IF NOT EXISTS test_runs (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            batch_id TEXT UNIQUE NOT NULL,
            started_at TIMESTAMP NOT NULL,
            completed_at TIMESTAMP,
            total_questions INTEGER,
            completed_questions INTEGER DEFAULT 0,
            passed_questions INTEGER DEFAULT 0,
            failed_questions INTEGER DEFAULT 0,
            error_questions INTEGER DEFAULT 0,
            avg_response_time_ms REAL,
            avg_score REAL,
            model_version TEXT,
            server_config TEXT,
            notes TEXT
        )
    """)

    # Individual test results
    cursor.execute("""
        CREATE TABLE IF NOT EXISTS test_results (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            batch_id TEXT NOT NULL,
            question_id INTEGER NOT NULL,
            question_text TEXT NOT NULL,
            expected_key_points TEXT,
            response_text TEXT,
            response_time_ms REAL,
            ollama_instance TEXT,
            input_tokens INTEGER,
            output_tokens INTEGER,
            llm_required_expected BOOLEAN,
            llm_was_used BOOLEAN,
            score REAL,
            score_reasoning TEXT,
            key_points_found TEXT,
            key_points_missing TEXT,
            passed BOOLEAN,
            error_message TEXT,
            retry_count INTEGER DEFAULT 0,
            created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
            FOREIGN KEY (batch_id) REFERENCES test_runs(batch_id),
            FOREIGN KEY (question_id) REFERENCES test_questions(id)
        )
    """)

    # Config test results
    cursor.execute("""
        CREATE TABLE IF NOT EXISTS config_test_results (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            batch_id TEXT NOT NULL,
            test_id INTEGER NOT NULL,
            test_name TEXT NOT NULL,
            input_config TEXT,
            expected_valid BOOLEAN,
            actual_valid BOOLEAN,
            expected_violations TEXT,
            actual_violations TEXT,
            response_time_ms REAL,
            passed BOOLEAN,
            error_message TEXT,
            created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
            FOREIGN KEY (batch_id) REFERENCES test_runs(batch_id),
            FOREIGN KEY (test_id) REFERENCES config_rules_tests(id)
        )
    """)

    # Create indexes
    cursor.execute(
        "CREATE INDEX IF NOT EXISTS idx_results_batch ON test_results(batch_id)"
    )
    cursor.execute(
        "CREATE INDEX IF NOT EXISTS idx_results_passed ON test_results(passed)"
    )
    cursor.execute(
        "CREATE INDEX IF NOT EXISTS idx_config_results_batch ON config_test_results(batch_id)"
    )

    conn.commit()


def query_hpe_specs(question: str, timeout: int = TIMEOUT) -> Dict[str, Any]:
    """Send a query to the HPE Specs server using OpenAI-compatible endpoint."""
    start_time = time.time()

    try:
        # Use OpenAI-compatible chat completions endpoint
        response = requests.post(
            HPE_SPECS_URL,
            json={
                "model": "hpe-specs",
                "messages": [{"role": "user", "content": question}],
                "stream": False,
            },
            timeout=timeout,
            headers={"Content-Type": "application/json"},
        )
        response.raise_for_status()

        elapsed_ms = (time.time() - start_time) * 1000
        result = response.json()

        # Extract response from OpenAI format
        content = ""
        if "choices" in result and len(result["choices"]) > 0:
            content = result["choices"][0].get("message", {}).get("content", "")

        usage = result.get("usage", {})

        return {
            "success": True,
            "response": content,
            "response_time_ms": elapsed_ms,
            "llm_used": True,
            "ollama_instance": result.get("ollama_instance"),
            "input_tokens": usage.get("prompt_tokens"),
            "output_tokens": usage.get("completion_tokens"),
        }
    except requests.exceptions.Timeout:
        return {
            "success": False,
            "error": "Request timed out",
            "response_time_ms": (time.time() - start_time) * 1000,
        }
    except requests.exceptions.RequestException as e:
        return {
            "success": False,
            "error": str(e),
            "response_time_ms": (time.time() - start_time) * 1000,
        }


def score_response(
    question: str, answer_text: str, expected_key_points: List[str]
) -> Dict[str, Any]:
    """Use LLM to score the response against expected key points."""

    prompt = f"""You are evaluating a response from a technical documentation assistant.

QUESTION: {question}

RESPONSE TO EVALUATE:
{answer_text}

EXPECTED KEY POINTS (the response should contain or address these):
{json.dumps(expected_key_points, indent=2)}

SCORING INSTRUCTIONS:
1. Check if each key point is addressed in the response (exact wording not required, meaning matters)
2. Give a score from 0.0 to 1.0 where:
   - 1.0 = All key points addressed correctly
   - 0.75 = Most key points addressed
   - 0.5 = About half addressed
   - 0.25 = Few points addressed
   - 0.0 = No key points addressed or response is wrong/irrelevant

Respond in this exact JSON format:
{{
    "score": <float 0.0-1.0>,
    "reasoning": "<brief explanation>",
    "key_points_found": ["<list of key points that were addressed>"],
    "key_points_missing": ["<list of key points that were NOT addressed>"]
}}

JSON RESPONSE:"""

    try:
        scoring_resp = requests.post(
            OLLAMA_URL,
            json={
                "model": SCORING_MODEL,
                "prompt": prompt,
                "stream": False,
                "options": {"temperature": 0.1},
            },
            timeout=60,
        )
        scoring_resp.raise_for_status()

        result_text = scoring_resp.json().get("response", "")

        # Parse JSON from response - try multiple extraction methods
        json_str = None

        # Method 1: Find JSON block
        json_start = result_text.find("{")
        json_end = result_text.rfind("}") + 1

        if json_start >= 0 and json_end > json_start:
            json_str = result_text[json_start:json_end]

            # Clean up common issues
            # Remove trailing commas before closing brackets
            json_str = re.sub(r",\s*}", "}", json_str)
            json_str = re.sub(r",\s*]", "]", json_str)
            # Fix unquoted keys
            json_str = re.sub(r"(\w+):", r'"\1":', json_str)
            # Remove duplicate quotes
            json_str = re.sub(r'""(\w+)""', r'"\1"', json_str)

        if json_str:
            try:
                result = json.loads(json_str)
                return {
                    "success": True,
                    "score": float(result.get("score", 0)),
                    "reasoning": result.get("reasoning", ""),
                    "key_points_found": result.get("key_points_found", []),
                    "key_points_missing": result.get("key_points_missing", []),
                }
            except json.JSONDecodeError:
                # If JSON parsing fails, try to extract score manually
                score_match = re.search(r'"score"\s*:\s*([\d.]+)', result_text)
                if score_match:
                    return {
                        "success": True,
                        "score": float(score_match.group(1)),
                        "reasoning": "Partial parse - extracted score only",
                        "key_points_found": [],
                        "key_points_missing": expected_key_points,
                    }

        return {
            "success": False,
            "score": 0,
            "reasoning": "Could not parse scoring response",
            "key_points_found": [],
            "key_points_missing": expected_key_points,
        }

    except Exception as e:
        return {
            "success": False,
            "score": 0,
            "reasoning": f"Scoring error: {str(e)}",
            "key_points_found": [],
            "key_points_missing": expected_key_points,
        }


def run_single_test(question_row: tuple, batch_id: str) -> Dict[str, Any]:
    """Run a single test question and return results."""
    global completed_count

    (
        q_id,
        category,
        subcategory,
        persona,
        question,
        expected_key_points_json,
        llm_required,
        model_scope,
        difficulty,
    ) = question_row

    expected_key_points = json.loads(expected_key_points_json)

    # Query the HPE Specs server
    query_result = query_hpe_specs(question)

    result = {
        "question_id": q_id,
        "question_text": question,
        "expected_key_points": expected_key_points_json,
        "batch_id": batch_id,
        "llm_required_expected": llm_required,
        "retry_count": 0,
    }

    if not query_result["success"]:
        result.update(
            {
                "response_text": None,
                "response_time_ms": query_result.get("response_time_ms"),
                "error_message": query_result.get("error"),
                "passed": False,
                "score": 0,
            }
        )
    else:
        response_text = query_result["response"]

        # Score the response
        score_result = score_response(question, response_text, expected_key_points)

        # Determine pass/fail (score >= 0.5 is pass)
        passed = score_result["score"] >= 0.5

        result.update(
            {
                "response_text": response_text,
                "response_time_ms": query_result["response_time_ms"],
                "ollama_instance": query_result.get("ollama_instance"),
                "input_tokens": query_result.get("input_tokens"),
                "output_tokens": query_result.get("output_tokens"),
                "llm_was_used": query_result.get("llm_used"),
                "score": score_result["score"],
                "score_reasoning": score_result["reasoning"],
                "key_points_found": json.dumps(score_result["key_points_found"]),
                "key_points_missing": json.dumps(score_result["key_points_missing"]),
                "passed": passed,
                "error_message": None,
            }
        )

    # Update progress
    with progress_lock:
        completed_count += 1
        print(
            f"  [{completed_count}/{total_count}] Q{q_id}: {'PASS' if result.get('passed') else 'FAIL'} (score: {result.get('score', 0):.2f}, {result.get('response_time_ms', 0):.0f}ms)"
        )

    return result


def save_result(conn: sqlite3.Connection, result: Dict[str, Any]):
    """Save a single test result to the database."""
    cursor = conn.cursor()
    cursor.execute(
        """
        INSERT INTO test_results (
            batch_id, question_id, question_text, expected_key_points,
            response_text, response_time_ms, ollama_instance,
            input_tokens, output_tokens, llm_required_expected, llm_was_used,
            score, score_reasoning, key_points_found, key_points_missing,
            passed, error_message, retry_count
        ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
    """,
        (
            result["batch_id"],
            result["question_id"],
            result["question_text"],
            result["expected_key_points"],
            result.get("response_text"),
            result.get("response_time_ms"),
            result.get("ollama_instance"),
            result.get("input_tokens"),
            result.get("output_tokens"),
            result.get("llm_required_expected"),
            result.get("llm_was_used"),
            result.get("score"),
            result.get("score_reasoning"),
            result.get("key_points_found"),
            result.get("key_points_missing"),
            result.get("passed"),
            result.get("error_message"),
            result.get("retry_count", 0),
        ),
    )
    conn.commit()


def run_tests(
    conn: sqlite3.Connection,
    batch_id: str,
    category: Optional[str] = None,
    difficulty: Optional[str] = None,
    limit: Optional[int] = None,
    concurrent: int = MAX_CONCURRENT,
) -> Dict[str, Any]:
    """Run test questions and store results."""
    global total_count, completed_count

    cursor = conn.cursor()

    # Build query
    query = """
        SELECT id, category, subcategory, persona, question, 
               expected_key_points, expected_llm_required, model_scope, difficulty
        FROM test_questions
        WHERE 1=1
    """
    params = []

    if category:
        query += " AND category = ?"
        params.append(category)

    if difficulty:
        query += " AND difficulty = ?"
        params.append(difficulty)

    query += " ORDER BY id"

    if limit:
        query += " LIMIT ?"
        params.append(limit)

    cursor.execute(query, params)
    questions = cursor.fetchall()

    total_count = len(questions)
    completed_count = 0

    if total_count == 0:
        print("No questions match the criteria.")
        return {"total": 0, "passed": 0, "failed": 0, "errors": 0}

    print(f"\nRunning {total_count} tests with batch_id: {batch_id}")
    print(f"Concurrency: {concurrent}")
    print("-" * 60)

    # Create test run record
    cursor.execute(
        """
        INSERT INTO test_runs (batch_id, started_at, total_questions, model_version)
        VALUES (?, ?, ?, ?)
    """,
        (batch_id, datetime.now().isoformat(), total_count, SCORING_MODEL),
    )
    conn.commit()

    # Run tests with thread pool
    passed = 0
    failed = 0
    errors = 0
    total_time = 0
    total_score = 0

    start_time = time.time()

    with ThreadPoolExecutor(max_workers=concurrent) as executor:
        futures = {executor.submit(run_single_test, q, batch_id): q for q in questions}

        for future in as_completed(futures):
            try:
                result = future.result()
                save_result(conn, result)

                if result.get("error_message"):
                    errors += 1
                elif result.get("passed"):
                    passed += 1
                else:
                    failed += 1

                if result.get("response_time_ms"):
                    total_time += result["response_time_ms"]
                if result.get("score") is not None:
                    total_score += result["score"]

            except Exception as e:
                print(f"  Error processing result: {e}")
                errors += 1

    elapsed = time.time() - start_time
    avg_time = total_time / total_count if total_count > 0 else 0
    avg_score = total_score / (passed + failed) if (passed + failed) > 0 else 0

    # Update test run record
    cursor.execute(
        """
        UPDATE test_runs 
        SET completed_at = ?,
            completed_questions = ?,
            passed_questions = ?,
            failed_questions = ?,
            error_questions = ?,
            avg_response_time_ms = ?,
            avg_score = ?
        WHERE batch_id = ?
    """,
        (
            datetime.now().isoformat(),
            total_count,
            passed,
            failed,
            errors,
            avg_time,
            avg_score,
            batch_id,
        ),
    )
    conn.commit()

    print("-" * 60)
    print(f"\nTest Run Complete!")
    print(f"  Total Time: {elapsed:.1f}s")
    print(f"  Passed: {passed}/{total_count} ({100 * passed / total_count:.1f}%)")
    print(f"  Failed: {failed}/{total_count} ({100 * failed / total_count:.1f}%)")
    print(f"  Errors: {errors}/{total_count}")
    print(f"  Avg Response Time: {avg_time:.0f}ms")
    print(f"  Avg Score: {avg_score:.2f}")

    return {
        "total": total_count,
        "passed": passed,
        "failed": failed,
        "errors": errors,
        "avg_time_ms": avg_time,
        "avg_score": avg_score,
        "elapsed_seconds": elapsed,
    }


def generate_report(conn: sqlite3.Connection, batch_id: Optional[str] = None):
    """Generate a report for a test run."""
    cursor = conn.cursor()

    # Get the batch to report on
    if batch_id:
        cursor.execute("SELECT * FROM test_runs WHERE batch_id = ?", (batch_id,))
    else:
        cursor.execute("SELECT * FROM test_runs ORDER BY started_at DESC LIMIT 1")

    run = cursor.fetchone()
    if not run:
        print("No test runs found.")
        return

    batch_id = run[1]

    print(f"\n{'=' * 60}")
    print(f"TEST RUN REPORT: {batch_id}")
    print(f"{'=' * 60}")
    print(f"Started:    {run[2]}")
    print(f"Completed:  {run[3]}")
    print(f"Total:      {run[4]}")
    print(
        f"Passed:     {run[6]} ({100 * run[6] / run[4]:.1f}%)"
        if run[4]
        else "Passed: 0"
    )
    print(f"Failed:     {run[7]}")
    print(f"Errors:     {run[8]}")
    print(f"Avg Time:   {run[9]:.0f}ms" if run[9] else "Avg Time: N/A")
    print(f"Avg Score:  {run[10]:.2f}" if run[10] else "Avg Score: N/A")

    # Breakdown by category
    print(f"\n{'=' * 60}")
    print("RESULTS BY CATEGORY")
    print(f"{'=' * 60}")

    cursor.execute(
        """
        SELECT 
            tq.category,
            COUNT(*) as total,
            SUM(CASE WHEN tr.passed = 1 THEN 1 ELSE 0 END) as passed,
            AVG(tr.score) as avg_score,
            AVG(tr.response_time_ms) as avg_time
        FROM test_results tr
        JOIN test_questions tq ON tr.question_id = tq.id
        WHERE tr.batch_id = ?
        GROUP BY tq.category
        ORDER BY tq.category
    """,
        (batch_id,),
    )

    for row in cursor.fetchall():
        cat, total, passed, avg_score, avg_time = row
        pct = 100 * passed / total if total > 0 else 0
        print(
            f"  {cat:15} {passed:3}/{total:3} ({pct:5.1f}%)  score: {avg_score:.2f}  time: {avg_time:.0f}ms"
        )

    # Breakdown by difficulty
    print(f"\n{'=' * 60}")
    print("RESULTS BY DIFFICULTY")
    print(f"{'=' * 60}")

    cursor.execute(
        """
        SELECT 
            tq.difficulty,
            COUNT(*) as total,
            SUM(CASE WHEN tr.passed = 1 THEN 1 ELSE 0 END) as passed,
            AVG(tr.score) as avg_score
        FROM test_results tr
        JOIN test_questions tq ON tr.question_id = tq.id
        WHERE tr.batch_id = ?
        GROUP BY tq.difficulty
        ORDER BY CASE tq.difficulty 
            WHEN 'easy' THEN 1 
            WHEN 'medium' THEN 2 
            WHEN 'hard' THEN 3 
        END
    """,
        (batch_id,),
    )

    for row in cursor.fetchall():
        diff, total, passed, avg_score = row
        pct = 100 * passed / total if total > 0 else 0
        print(
            f"  {diff:10} {passed:3}/{total:3} ({pct:5.1f}%)  avg score: {avg_score:.2f}"
        )

    # Breakdown by persona
    print(f"\n{'=' * 60}")
    print("RESULTS BY PERSONA")
    print(f"{'=' * 60}")

    cursor.execute(
        """
        SELECT 
            tq.persona,
            COUNT(*) as total,
            SUM(CASE WHEN tr.passed = 1 THEN 1 ELSE 0 END) as passed,
            AVG(tr.score) as avg_score
        FROM test_results tr
        JOIN test_questions tq ON tr.question_id = tq.id
        WHERE tr.batch_id = ?
        GROUP BY tq.persona
        ORDER BY tq.persona
    """,
        (batch_id,),
    )

    for row in cursor.fetchall():
        persona, total, passed, avg_score = row
        pct = 100 * passed / total if total > 0 else 0
        print(
            f"  {persona:15} {passed:3}/{total:3} ({pct:5.1f}%)  avg score: {avg_score:.2f}"
        )

    # Failed questions
    print(f"\n{'=' * 60}")
    print("FAILED QUESTIONS (lowest scores)")
    print(f"{'=' * 60}")

    cursor.execute(
        """
        SELECT 
            tr.question_id,
            tr.question_text,
            tr.score,
            tr.score_reasoning,
            tr.key_points_missing
        FROM test_results tr
        WHERE tr.batch_id = ? AND tr.passed = 0
        ORDER BY tr.score ASC
        LIMIT 10
    """,
        (batch_id,),
    )

    for row in cursor.fetchall():
        q_id, q_text, score, reasoning, missing = row
        print(f"\n  Q{q_id} (score: {score:.2f})")
        print(f"    Question: {q_text[:80]}...")
        print(f"    Reason: {reasoning[:100]}..." if reasoning else "    Reason: N/A")
        if missing:
            missing_list = json.loads(missing)
            if missing_list:
                print(f"    Missing: {', '.join(missing_list[:3])}")

    # Historical comparison
    print(f"\n{'=' * 60}")
    print("HISTORICAL COMPARISON (last 5 runs)")
    print(f"{'=' * 60}")

    cursor.execute("""
        SELECT 
            batch_id,
            started_at,
            total_questions,
            passed_questions,
            avg_score,
            avg_response_time_ms
        FROM test_runs
        ORDER BY started_at DESC
        LIMIT 5
    """)

    print(
        f"  {'Batch ID':<20} {'Date':<12} {'Pass Rate':<12} {'Avg Score':<12} {'Avg Time'}"
    )
    print(f"  {'-' * 20} {'-' * 12} {'-' * 12} {'-' * 12} {'-' * 10}")

    for row in cursor.fetchall():
        batch, started, total, passed, avg_score, avg_time = row
        pct = f"{100 * passed / total:.1f}%" if total else "N/A"
        date = started[:10] if started else "N/A"
        score_str = f"{avg_score:.2f}" if avg_score else "N/A"
        time_str = f"{avg_time:.0f}ms" if avg_time else "N/A"
        print(f"  {batch:<20} {date:<12} {pct:<12} {score_str:<12} {time_str}")


def main():
    global DB_PATH, HPE_SPECS_URL

    parser = argparse.ArgumentParser(description="HPE Specs Assistant Test Runner")
    parser.add_argument("--category", help="Filter by category")
    parser.add_argument("--difficulty", help="Filter by difficulty (easy/medium/hard)")
    parser.add_argument("--limit", type=int, help="Limit number of tests")
    parser.add_argument("--batch-id", help="Custom batch ID (default: auto-generated)")
    parser.add_argument(
        "--concurrent", type=int, default=MAX_CONCURRENT, help="Concurrent requests"
    )
    parser.add_argument(
        "--report", action="store_true", help="Generate report instead of running tests"
    )
    parser.add_argument("--report-batch", help="Generate report for specific batch ID")
    parser.add_argument("--db", default=DB_PATH, help="Database path")
    parser.add_argument("--server", default=HPE_SPECS_URL, help="HPE Specs server URL")

    args = parser.parse_args()

    DB_PATH = args.db
    HPE_SPECS_URL = args.server

    # Connect to database
    conn = sqlite3.connect(args.db)

    # Initialize schema
    init_results_schema(conn)

    if args.report or args.report_batch:
        generate_report(conn, args.report_batch)
    else:
        # Generate batch ID
        batch_id = (
            args.batch_id
            or f"run_{datetime.now().strftime('%Y%m%d_%H%M%S')}_{uuid.uuid4().hex[:6]}"
        )

        # Run tests
        run_tests(
            conn,
            batch_id,
            category=args.category,
            difficulty=args.difficulty,
            limit=args.limit,
            concurrent=args.concurrent,
        )

        # Generate report
        generate_report(conn, batch_id)

    conn.close()


if __name__ == "__main__":
    main()
