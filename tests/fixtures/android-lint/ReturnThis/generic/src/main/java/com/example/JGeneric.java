package com.example;

import androidx.annotation.ReturnThis;

class JSetter<T> {
    @ReturnThis
    JSetter<T> set(T value) {
        return this;
    }

    JSetter<T> set(String value) {
        return this;
    }
}

class JIntSetter extends JSetter<Integer> {
    // Overrides the annotated set(T), with T = Integer.
    @Override
    JSetter<Integer> set(Integer value) {
        return new JIntSetter();
    }

    // Overrides set(String), which is not annotated.
    @Override
    JSetter<Integer> set(String value) {
        return new JIntSetter();
    }
}

// T reaches JSetter through a generic class in between.
class JMiddle<U> extends JSetter<U> {}

class JLongSetter extends JMiddle<Long> {
    @Override
    JSetter<Long> set(Long value) {
        return new JLongSetter();
    }
}

interface JBuilder<B> {
    @ReturnThis
    JBuilder<B> with(B value);
}

class JTextBuilder implements JBuilder<CharSequence> {
    @Override
    public JBuilder<CharSequence> with(CharSequence value) {
        return new JTextBuilder();
    }
}

// A raw supertype erases T to Object.
@SuppressWarnings("rawtypes")
class JRawSetter extends JSetter {
    @Override
    JSetter set(Object value) {
        return new JRawSetter();
    }
}

class JReader<T> {
    @ReturnThis
    JReader<T> readAll(java.util.List<? extends T> values) {
        return this;
    }

    @ReturnThis
    JReader<T> sortWith(java.util.Comparator<? super T> comparator) {
        return this;
    }
}

// A wildcard bound keeps T apart from `extends` and `super`: these override readAll and sortWith.
class JTextReader extends JReader<CharSequence> {
    @Override
    JReader<CharSequence> readAll(java.util.List<? extends CharSequence> values) {
        return new JTextReader();
    }

    @Override
    JReader<CharSequence> sortWith(java.util.Comparator<? super CharSequence> comparator) {
        return new JTextReader();
    }
}
