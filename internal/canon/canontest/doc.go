// Package canontest holds test data of the canonical form that more than one package
// tests with: the golden vectors of the stored form that have an output, and a generator of
// documents with the means to apply a diff to one. The canon package's own tests use
// them. A store's conformance suite stores each vector and reads the same text back,
// and applies the diffs that the store gives back for generated documents.
package canontest
