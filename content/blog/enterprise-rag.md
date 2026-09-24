---
title: "Searching through a million records"
description: "A permission-aware relational retrieval architecture for Enterprise ERP"
date: 2026-08-27
category: tech
draft: true
hero_image: /images/rejini.jpg
hero_image_source: "google images"
---

finding one record in a million is easy when you know its identifier. finding the right set of related records, spread across multiple ERP applications and protected by different access rules, is considerably harder.

enterprise information does not behave like a collection of independent documents.

a purchase order may connect to a supplier, an inventory receipt, a quality inspection, and a manufacturing workflow. answering even a simple question can require traversing these relationships while combining exact search, semantic similarity, structured filters, and user permissions.

this article designs a permission-aware retrieval architecture for an **enterprise ERP** containing approximately one million records. It explores how lexical search, vector retrieval, relational traversal, and structured queries can work together without exposing restricted data or losing source traceability.

all systems, examples, entities, and measurements in this article are synthetic. The architecture is a reference design and does not represent any organization’s internal systems.

## why is this not just a search problem?

at this scale (1M records), the record count is not just the primary challenge. there are much harder problems that we should solve.. like heterogeneity of schemas across multiple applications & their relationships between, authorization.. finally freshness. before designing the system, we need to define what a "record" means and what users expect to retrieve.


